// Extracted from AIStudio2API for an offline probe. Event literals below
// explicitly initialize the embedded Part field of the pinned Event type.
package receive

import (
	bufio "bufio"
	bytes "bytes"
	base64 "encoding/base64"
	binary "encoding/binary"
	json "encoding/json"
	errors "errors"
	fmt "fmt"
	io "io"
	http "net/http"
	slices "slices"
	sort "sort"
	strconv "strconv"
	strings "strings"
	time "time"
	unicode "unicode"
)

var (
	// ErrInvalidArgument 表示请求参数在发送前已确定无效
	ErrInvalidArgument = errors.New("AI Studio 请求参数无效")
	// ErrModelNotFound 表示实时目录中不存在请求模型
	ErrModelNotFound = errors.New("AI Studio 实时目录中没有请求模型")
	// ErrNoEligibleAccount 表示没有账户具备请求所需能力
	ErrNoEligibleAccount = errors.New("没有符合条件的 AI Studio 账户")
	// errNoAccounts 表示账户池中没有任何账户
	errNoAccounts = fmt.Errorf("%w：在管理页面账户页添加账户", ErrNoEligibleAccount)
	// ErrAccountNotFound 表示稳定账户 ID 不存在
	ErrAccountNotFound = errors.New("账户不存在")
	// ErrAccountExists 表示同一邮箱的账户目录已存在
	ErrAccountExists = errors.New("账户已存在")
	// ErrAccountLeased 表示账户当前存在进程内或跨进程租约
	ErrAccountLeased = errors.New("账户正在使用")
	// ErrAccountCoolingDown 表示租约账户在请求发出前进入冷却
	ErrAccountCoolingDown = errors.New("账户已进入冷却")
	// ErrResourceNotFound 表示资源没有创建账户映射
	ErrResourceNotFound = errors.New("资源账户映射不存在")
)

func cloneRaw(raw json.RawMessage) json.RawMessage {
	return append(json.RawMessage(nil), raw...)
}

// RPCError 保存上游状态和协议错误码
type RPCError struct {
	Method     string
	StatusCode int
	Code       int64
	Message    string
	Metadata   map[string]string
	RetryDelay time.Duration
	// PerUserQuota 表示写代码助手步骤失败带每用户额度标记
	PerUserQuota bool
}

// ContextOverflow 返回错误是否为上游报告的输入 token 超过模型上限
func (e *RPCError) ContextOverflow() bool {
	return e.StatusCode == http.StatusBadRequest && strings.Contains(e.Message, "input token count exceeds the maximum number of tokens allowed")
}

// accessDenial 返回官网对该 403、协议错误码 7 的消息跳转的拒绝原因，其他错误返回 nil
func (e *RPCError) accessDenial() *AccessDenial {
	if e.StatusCode != http.StatusForbidden || e.Code != 7 {
		return nil
	}
	return DenialForMessage(e.Message)
}

// Error 返回结构化上游错误
func (e *RPCError) Error() string {
	if denial := e.accessDenial(); denial != nil {
		return fmt.Sprintf("AI Studio %s 返回 HTTP %d、协议错误码 %d: %s（%v）", e.Method, e.StatusCode, e.Code, e.Message, denial)
	}
	if e.Code != 0 {
		return fmt.Sprintf("AI Studio %s 返回 HTTP %d、协议错误码 %d: %s", e.Method, e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("AI Studio %s 返回 HTTP %d: %s", e.Method, e.StatusCode, e.Message)
}

// StatusError 以 gRPC 状态名代替 HTTP 状态码写出 401 或 403 的上游方法、协议错误码与原因
func (e *RPCError) StatusError() string {
	status := "PERMISSION_DENIED"
	if e.StatusCode == http.StatusUnauthorized {
		status = "UNAUTHENTICATED"
	}
	if e.Code != 0 {
		return fmt.Sprintf("AI Studio %s 返回 %s、协议错误码 %d: %s", e.Method, status, e.Code, e.Message)
	}
	return fmt.Sprintf("AI Studio %s 返回 %s: %s", e.Method, status, e.Message)
}

// Unwrap 把官网会跳转拒绝页的错误映射为对应的 AccessDenial
func (e *RPCError) Unwrap() error {
	if denial := e.accessDenial(); denial != nil {
		return denial
	}
	return nil
}

// HTTPStatus 返回上游 HTTP 状态
func (e *RPCError) HTTPStatus() int {
	return e.StatusCode
}

// RetryAt 返回上游给出的可重试时刻，没有重试时长时返回零值
func (e *RPCError) RetryAt(now time.Time) time.Time {
	if e.RetryDelay <= 0 {
		return time.Time{}
	}
	return now.Add(e.RetryDelay)
}

// DecodeRPCError 解析独立状态和流式封装中的上游错误
func DecodeRPCError(method string, statusCode int, raw []byte) *RPCError {
	rpcError := &RPCError{
		Method:     method,
		StatusCode: statusCode,
		Message:    http.StatusText(statusCode),
	}
	value, err := decodeJSONValue(raw)
	if err != nil {
		return rpcError
	}
	root, err := rawArray(value, "$", value)
	if err != nil || len(root) < 2 || isJSONNull(root[1]) {
		return rpcError
	}
	provider, providerPath := root, "$"
	if bytes.HasPrefix(bytes.TrimSpace(root[1]), []byte("[")) {
		provider, err = rawArray(root[1], "$[1]", value)
		if err != nil || len(provider) < 2 {
			return rpcError
		}
		providerPath = "$[1]"
	}
	if code, err := rawInt64(provider[0], providerPath+"[0]", value); err == nil {
		rpcError.Code = code
	}
	if message, err := rawString(provider[1], providerPath+"[1]", value); err == nil && message != "" {
		rpcError.Message = message
	}
	if len(provider) > 2 && !isJSONNull(provider[2]) {
		decodeRPCErrorMetadata(rpcError, provider[2])
	}
	if rpcError.RetryDelay <= 0 {
		rpcError.RetryDelay = messageRetryDelay(rpcError.Message)
	}
	return rpcError
}

// messageRetryDelay 读取错误消息中 retry in 之后的等待时长
func messageRetryDelay(message string) time.Duration {
	_, rest, _ := strings.Cut(strings.ToLower(message), "retry in ")
	value, _, _ := strings.Cut(rest, " ")
	delay, _ := time.ParseDuration(strings.TrimRight(value, "."))
	return delay
}

func decodeRPCErrorMetadata(rpcError *RPCError, raw json.RawMessage) {
	var details [][]json.RawMessage
	if err := json.Unmarshal(raw, &details); err != nil {
		return
	}
	for _, detail := range details {
		if len(detail) < 2 {
			continue
		}
		var typeURL string
		if err := json.Unmarshal(detail[0], &typeURL); err != nil {
			continue
		}
		if typeURL == "type.googleapis.com/google.rpc.RetryInfo" {
			var info []json.RawMessage
			if json.Unmarshal(detail[1], &info) == nil && len(info) > 0 {
				rpcError.RetryDelay = max(rpcError.RetryDelay, decodeRPCRetryDuration(info[0]))
			}
			continue
		}
		if typeURL != "type.googleapis.com/google.rpc.ErrorInfo" {
			continue
		}
		var info []json.RawMessage
		if err := json.Unmarshal(detail[1], &info); err != nil || len(info) < 3 {
			continue
		}
		var metadata [][]string
		if err := json.Unmarshal(info[2], &metadata); err != nil {
			continue
		}
		for _, pair := range metadata {
			if len(pair) < 2 || pair[0] == "" {
				continue
			}
			if rpcError.Metadata == nil {
				rpcError.Metadata = make(map[string]string)
			}
			rpcError.Metadata[pair[0]] = pair[1]
		}
	}
}

// decodeRPCRetryDuration 读取 RetryInfo 中的秒与纳秒
func decodeRPCRetryDuration(raw json.RawMessage) time.Duration {
	var fields []json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) == 0 {
		return 0
	}
	var seconds json.Number
	if json.Unmarshal(fields[0], &seconds) != nil {
		return 0
	}
	delay, err := time.ParseDuration(seconds.String() + "s")
	if err != nil || delay < 0 {
		return 0
	}
	if len(fields) > 1 && !isJSONNull(fields[1]) {
		var nanos int64
		if json.Unmarshal(fields[1], &nanos) != nil || nanos < 0 || nanos >= int64(time.Second) {
			return 0
		}
		delay += time.Duration(nanos)
	}
	return delay
}

// ProtocolEvidenceError 保存无法解释的协议位置和原始值
type ProtocolEvidenceError struct {
	Method string
	Path   string
	Detail string
	Raw    json.RawMessage
}

// PromptFeedbackError 表示上游拒绝当前输入且没有返回候选
type PromptFeedbackError struct {
	Reason        string
	Message       string
	SafetyRatings []SafetyRating
	// Usage 是拦截帧中上游计入的输入用量
	Usage *Usage
	Raw   json.RawMessage
}

// InputBlocked 表示上游按输入本身（安全设置、屏蔽词、禁止内容）拦截请求，同一输入重发仍被拦截
func (e *PromptFeedbackError) InputBlocked() bool {
	switch e.Reason {
	case "safety", "blocklist", "prohibited_content":
		return true
	}
	return false
}

// ContentPolicyError 表示上游以内容策略类原因结束生成
type ContentPolicyError struct {
	Reason  string
	Message string
	// Usage 是下游还没有收到事件就结束时上游给出的用量
	Usage *Usage
}

// AbnormalFinishError 表示上游以格式错误的函数调用、意外的工具调用或格式错误的响应结束且这次生成没有任何输出
type AbnormalFinishError struct {
	Reason  string
	Message string
	// Usage 是上游最后给出的用量
	Usage *Usage
}

// Error 返回上游异常结束生成的原因
func (e *AbnormalFinishError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("AI Studio 异常结束生成且没有输出: %s: %s", strings.ToUpper(e.Reason), e.Message)
	}
	return fmt.Sprintf("AI Studio 异常结束生成且没有输出: %s", strings.ToUpper(e.Reason))
}

// Error 返回上游结束生成的内容策略原因
func (e *ContentPolicyError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("AI Studio 因内容策略结束生成: %s: %s", strings.ToUpper(e.Reason), e.Message)
	}
	return fmt.Sprintf("AI Studio 因内容策略结束生成: %s", strings.ToUpper(e.Reason))
}

// Error 返回协议证据错误
func (e *ProtocolEvidenceError) Error() string {
	if e.Method == "" {
		return fmt.Sprintf("协议位置 %s: %s", e.Path, e.Detail)
	}
	return fmt.Sprintf("AI Studio %s 协议位置 %s: %s", e.Method, e.Path, e.Detail)
}

// Error 返回上游输入拒绝原因
func (e *PromptFeedbackError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("AI Studio 拒绝当前输入: %s: %s", e.Reason, e.Message)
	}
	return fmt.Sprintf("AI Studio 拒绝当前输入: %s", e.Reason)
}

// Unwrap 将输入拒绝映射为无效请求
func (e *PromptFeedbackError) Unwrap() error {
	return ErrInvalidArgument
}

// errMissingFinishFrame 表示上游生成流在完成帧之前正常结束
var errMissingFinishFrame = errors.New("流结束前没有完成帧")

// StreamInterruptedError 表示上游生成流在完成帧之前中断或结束
type StreamInterruptedError struct {
	Method string
	Frames int
	Err    error
}

// Error 返回中断前已接收的帧数与读取错误
func (e *StreamInterruptedError) Error() string {
	return fmt.Sprintf("AI Studio %s 上游流中断（已接收 %d 帧）: %v", e.Method, e.Frames, e.Err)
}

// Unwrap 返回读取错误
func (e *StreamInterruptedError) Unwrap() error {
	return e.Err
}

// streamReadRecorder 记录生成流读取时的非 EOF 错误
type streamReadRecorder struct {
	source io.Reader
	err    error
}

func (reader *streamReadRecorder) Read(buffer []byte) (int, error) {
	count, err := reader.source.Read(buffer)
	if err != nil && err != io.EOF {
		reader.err = err
	}
	return count, err
}

// failure 在读取出错时返回流中断错误，否则返回解码错误
func (reader *streamReadRecorder) failure(method string, frames int, decodeErr error) error {
	if reader.err == nil {
		return decodeErr
	}
	return &StreamInterruptedError{Method: method, Frames: frames, Err: reader.err}
}

type sparseJSONReader struct {
	source        *bufio.Reader
	pending       []byte
	hole          [5]byte
	inString      bool
	escaped       bool
	previousToken byte
}

func newSparseJSONReader(source io.Reader) io.Reader {
	return &sparseJSONReader{source: bufio.NewReader(source)}
}

func (r *sparseJSONReader) Read(destination []byte) (int, error) {
	written := 0
	for written < len(destination) {
		if len(r.pending) > 0 {
			count := copy(destination[written:], r.pending)
			r.pending = r.pending[count:]
			written += count
			continue
		}
		if written > 0 && r.source.Buffered() == 0 {
			return written, nil
		}
		if r.source.Buffered() == 0 {
			if _, err := r.source.Peek(1); err != nil {
				if written > 0 {
					return written, nil
				}
				return 0, err
			}
		}
		chunk, _ := r.source.Peek(min(r.source.Buffered(), len(destination)-written))
		count, hole := r.scan(chunk)
		written += copy(destination[written:], chunk[:count])
		if hole {
			r.pending = append(append(r.hole[:0], "null"...), chunk[count])
			count++
		}
		_, _ = r.source.Discard(count)
	}
	return written, nil
}

// scan 按字节更新扫描状态，返回第一个前面是数组空位的字节的位置；没有空位时返回 len(chunk) 与 false；字符串内容按 bytes.IndexByte 跳到下一个引号或反斜杠
func (r *sparseJSONReader) scan(chunk []byte) (int, bool) {
	quote, slash := -1, -1
	next := func(cached *int, value byte, from int) int {
		if *cached < from {
			*cached = len(chunk)
			if index := bytes.IndexByte(chunk[from:], value); index >= 0 {
				*cached = from + index
			}
		}
		return *cached
	}
	for position := 0; position < len(chunk); position++ {
		if r.inString {
			if r.escaped {
				r.escaped = false
				continue
			}
			position = min(next(&quote, '"', position), next(&slash, '\\', position))
			if position == len(chunk) {
				break
			}
			if chunk[position] == '\\' {
				r.escaped = true
			} else {
				r.inString = false
			}
			continue
		}
		if r.emptySlot(chunk[position]) {
			return position, true
		}
	}
	return len(chunk), false
}

// emptySlot 按 value 更新扫描状态，返回 value 之前是否为数组空位
func (r *sparseJSONReader) emptySlot(value byte) bool {
	if r.inString {
		if r.escaped {
			r.escaped = false
		} else if value == '\\' {
			r.escaped = true
		} else if value == '"' {
			r.inString = false
		}
		return false
	}
	if value == '"' {
		r.inString = true
	}
	empty := value == ',' && (r.previousToken == '[' || r.previousToken == ',') || value == ']' && r.previousToken == ','
	if !unicode.IsSpace(rune(value)) {
		r.previousToken = value
	}
	return empty
}

func decodeJSONValue(raw []byte) (json.RawMessage, error) {
	decoder := json.NewDecoder(newSparseJSONReader(bytes.NewReader(raw)))
	decoder.UseNumber()
	var value json.RawMessage
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("JSON+protobuf 包含多个根值")
		}
		return nil, err
	}
	return value, nil
}

// decodeGenerateItems 依次把 GenerateContent 流 field 1 中的帧交给 consume：补齐空位后单遍切出各值并逐个校验，切分或校验不接受时按标准解码从最后交出的帧之后重放，最后交出的帧以同样结束方式的空值代替
func decodeGenerateItems(source io.Reader, consume func(json.RawMessage) error) error {
	reader := &streamReadRecorder{source: source}
	scanner := &frameScanner{source: newSparseJSONReader(reader)}
	frames, err := scanner.decode(consume)
	if err != errFrameReplay {
		return err
	}
	if scanner.err != nil {
		reader.source, reader.err = failedReader{scanner.err}, nil
	}
	data := slices.Concat(append(scanner.done, scanner.filled)...)[scanner.kept-scanner.doneAt:]
	ends := make([]int, len(scanner.ends))
	for index, end := range scanner.ends {
		ends[index] = end - scanner.kept
	}
	var head []byte
	if frames > 0 {
		head = []byte(`[[""`)
		if scanner.closed {
			head = []byte(`[[[]`)
		}
	}
	replay := &replayReader{data: data, ends: ends}
	return decodeGenerateItemsStandard(io.MultiReader(bytes.NewReader(head), replay, scanner.source), reader, frames, consume)
}

// errFrameReplay 表示单遍切分不接受当前输入，需要按标准解码重放
var errFrameReplay = errors.New("按标准解码重放")

// failedReader 每次读取都返回 err，重放读到原流结束或出错的位置时再次给出同一结果
type failedReader struct{ err error }

func (reader failedReader) Read([]byte) (int, error) {
	return 0, reader.err
}

// replayReader 按单遍切分时每次读取的边界重放已读到、尚未交出的字节，ends 为各次读取结束处在 data 中的位置
type replayReader struct {
	data []byte
	ends []int
	pos  int
}

func (reader *replayReader) Read(buffer []byte) (int, error) {
	if len(reader.ends) == 0 {
		return 0, io.EOF
	}
	count := copy(buffer, reader.data[reader.pos:reader.ends[0]])
	reader.pos += count
	if reader.pos == reader.ends[0] {
		reader.ends = reader.ends[1:]
	}
	return count, nil
}

// frameScanner 从补齐空位后的 GenerateContent 流中切出根数组内的各值：filled 从 mark 起是尚未切完的字节，此前读到的字节从流内位置 doneAt 起依次存入 done；kept 是最后交出的帧之后的流内位置，closed 表示该帧以括号结束，ends 保存 kept 之后每次读取结束时的流内位置，done 与 ends 只保留重放所需的部分
type frameScanner struct {
	source io.Reader
	done   [][]byte
	doneAt int
	kept   int
	closed bool
	filled []byte
	ends   []int
	read   int
	mark   int
	pos    int
	err    error
}

// delivered 记下 raw 已交出：此后重放从它之后开始，丢弃此前读到的字节与读取边界
func (s *frameScanner) delivered(raw []byte) {
	s.kept = s.read + s.pos
	s.closed = raw[len(raw)-1] == ']' || raw[len(raw)-1] == '}'
	clear(s.done)
	s.done = s.done[:0]
	s.doneAt = s.read
	ends := s.ends[:0]
	for _, end := range s.ends {
		if end > s.kept {
			ends = append(ends, end)
		}
	}
	s.ends = ends
}

// fill 再读一块数据，返回尚未切完的字节在 filled 中前移的距离；流已结束或读取出错时返回 false
func (s *frameScanner) fill() (int, bool) {
	shift := 0
	for s.err == nil {
		if cap(s.filled)-len(s.filled) < 16<<10 {
			shift += s.mark
			kept := s.filled[s.mark:]
			if s.mark > 0 {
				if len(s.done) == 0 {
					s.doneAt = s.read
				}
				s.done = append(s.done, s.filled[:s.mark:s.mark])
			}
			s.filled = append(make([]byte, 0, max(64<<10, 2*len(kept))), kept...)
			s.read, s.pos, s.mark = s.read+s.mark, s.pos-s.mark, 0
		}
		count, err := s.source.Read(s.filled[len(s.filled):cap(s.filled)])
		s.filled = s.filled[:len(s.filled)+count]
		s.err = err
		if count > 0 {
			s.ends = append(s.ends, s.read+len(s.filled))
			return shift, true
		}
	}
	return shift, false
}

// peek 跳过空白返回下一个字节，流已结束或读取出错时返回 false
func (s *frameScanner) peek() (byte, bool) {
	for {
		for ; s.pos < len(s.filled); s.pos++ {
			if char := s.filled[s.pos]; char != ' ' && char != '\t' && char != '\n' && char != '\r' {
				return char, true
			}
		}
		s.mark = s.pos
		if _, ok := s.fill(); !ok {
			return 0, false
		}
	}
}

// value 返回从当前位置开始的一个值的字节并前移到其后，字符串内容按 stringEnd 跳过；值为空或不完整时返回 false
func (s *frameScanner) value() ([]byte, bool) {
	s.mark = s.pos
	depth, position := 0, s.pos
	for {
		for position < len(s.filled) {
			switch s.filled[position] {
			case '"':
				from := position + 1
				end, closed := stringEnd(s.filled, from)
				for !closed {
					from = len(s.filled)
					for from > position+1 && s.filled[from-1] == '\\' {
						from--
					}
					shift, ok := s.fill()
					if !ok {
						return nil, false
					}
					position, from = position-shift, from-shift
					end, closed = stringEnd(s.filled, from)
				}
				position = end + 1
				if depth == 0 {
					return s.cut(position), true
				}
			case '[', '{':
				depth++
				position++
			case ']', '}':
				if depth == 0 {
					return s.cut(position), position > s.mark
				}
				depth--
				position++
				if depth == 0 {
					return s.cut(position), true
				}
			case ',', ' ', '\t', '\n', '\r':
				if depth == 0 {
					return s.cut(position), position > s.mark
				}
				position++
			default:
				position++
			}
		}
		shift, ok := s.fill()
		if !ok {
			return nil, false
		}
		position -= shift
	}
}

// cut 返回从 mark 到 end 的值并前移到 end
func (s *frameScanner) cut(end int) []byte {
	s.pos = end
	return s.filled[s.mark:end:end]
}

// decode 依次交出 field 1 的各帧，核对 field 2 的流尾状态与根数组结束，返回已交出的帧数；切分或校验不接受时返回 errFrameReplay
func (s *frameScanner) decode(consume func(json.RawMessage) error) (int, error) {
	frames := 0
	for range 2 {
		if char, ok := s.peek(); !ok || char != '[' {
			return frames, errFrameReplay
		}
		s.pos++
	}
	if char, ok := s.peek(); !ok {
		return frames, errFrameReplay
	} else if char == ']' {
		s.pos++
	} else {
		for {
			raw, ok := s.value()
			if !ok || !json.Valid(raw) {
				return frames, errFrameReplay
			}
			if err := consume(raw); err != nil {
				return frames, err
			}
			frames++
			s.delivered(raw)
			char, ok := s.peek()
			if !ok || char != ',' && char != ']' {
				return frames, errFrameReplay
			}
			s.pos++
			if char == ']' {
				break
			}
		}
	}
	for field := 1; ; field++ {
		char, ok := s.peek()
		if !ok || char != ',' && char != ']' {
			return frames, errFrameReplay
		}
		s.pos++
		if char == ']' {
			break
		}
		if _, ok := s.peek(); !ok {
			return frames, errFrameReplay
		}
		raw, ok := s.value()
		if !ok || !json.Valid(raw) {
			return frames, errFrameReplay
		}
		if field == 1 {
			if err := trailerError("GenerateContent", raw); err != nil {
				return frames, err
			}
		}
	}
	if _, ok := s.peek(); ok || s.err != io.EOF {
		return frames, errFrameReplay
	}
	return frames, nil
}

// decodeGenerateItemsStandard 以标准 JSON 解码逐个读取补齐空位后的 GenerateContent 流，前 skip 帧已经交出，不再交给 consume；skip 大于 0 时 source 以代替最后交出那一帧的占位值开始
func decodeGenerateItemsStandard(source io.Reader, reader *streamReadRecorder, skip int, consume func(json.RawMessage) error) error {
	decoder := json.NewDecoder(source)
	decoder.UseNumber()
	index := max(skip-1, 0)
	fail := func(path string, err error) error {
		return reader.failure("GenerateContent", index, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: err.Error()})
	}
	rootStart, err := decoder.Token()
	if err != nil {
		return fail("$", err)
	}
	if delimiter, ok := rootStart.(json.Delim); !ok || delimiter != '[' {
		return &ProtocolEvidenceError{Method: "GenerateContent", Path: "$", Detail: "根值不是数组"}
	}
	if !decoder.More() {
		return reader.failure("GenerateContent", index, &ProtocolEvidenceError{Method: "GenerateContent", Path: "$", Detail: "根数组缺少 field 1"})
	}
	fieldStart, err := decoder.Token()
	if err != nil {
		return fail("$[0]", err)
	}
	if delimiter, ok := fieldStart.(json.Delim); !ok || delimiter != '[' {
		return &ProtocolEvidenceError{Method: "GenerateContent", Path: "$[0]", Detail: "field 1 不是 repeated 数组"}
	}
	for decoder.More() {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return fail(fmt.Sprintf("$[0][%d]", index), err)
		}
		if index >= skip {
			if err := consume(raw); err != nil {
				return err
			}
		}
		index++
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
		if err != nil {
			return fail("$[0]", err)
		}
		return &ProtocolEvidenceError{Method: "GenerateContent", Path: "$[0]", Detail: "field 1 没有正常结束"}
	}
	fieldIndex := 1
	for decoder.More() {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return fail(fmt.Sprintf("$[%d]", fieldIndex), err)
		}
		if fieldIndex == 1 {
			if err := trailerError("GenerateContent", raw); err != nil {
				return err
			}
		}
		fieldIndex++
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
		if err != nil {
			return fail("$", err)
		}
		return &ProtocolEvidenceError{Method: "GenerateContent", Path: "$", Detail: "根数组没有正常结束"}
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return &ProtocolEvidenceError{Method: "GenerateContent", Path: "$", Detail: "响应后存在第二个根值", Raw: extra}
		}
		return fail("$", err)
	}
	return nil
}

// trailerError 解码流式响应列表之后的 google.rpc 状态，code 不为 0 时返回上游错误
func trailerError(method string, raw json.RawMessage) error {
	status, err := rawArray(raw, "$[1]", raw)
	if err != nil || len(status) == 0 {
		return &ProtocolEvidenceError{Method: method, Path: "$[1]", Detail: "流尾状态无效", Raw: cloneRaw(raw)}
	}
	code, err := rawInt64(status[0], "$[1][0]", raw)
	if err != nil {
		return withMethod(err, method)
	}
	if code == 0 {
		return nil
	}
	statusCode := http.StatusBadGateway
	if mapped, ok := interactionStatusHTTP[code]; ok {
		statusCode = mapped
	}
	return DecodeRPCError(method, statusCode, raw)
}

func rawArray(raw json.RawMessage, path string, evidence json.RawMessage) ([]json.RawMessage, error) {
	var values []json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, &ProtocolEvidenceError{Path: path, Detail: "期望数组", Raw: cloneEvidence(raw, evidence)}
	}
	return values, nil
}

func rawString(raw json.RawMessage, path string, evidence json.RawMessage) (string, error) {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", &ProtocolEvidenceError{Path: path, Detail: "期望字符串", Raw: cloneEvidence(raw, evidence)}
	}
	return value, nil
}

// splitArray 返回与 rawArray 相同的元素与错误，raw 须为合法 JSON：按顶层逗号切分数组，元素追加到调用方提供的 values 之后，与 raw 共用字节且容量截止到元素末尾
func splitArray(raw json.RawMessage, path string, evidence json.RawMessage, values []json.RawMessage) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, &ProtocolEvidenceError{Path: path, Detail: "期望数组", Raw: cloneEvidence(raw, evidence)}
	}
	depth, start := 0, 1
	for position := 1; position < len(trimmed); position++ {
		switch trimmed[position] {
		case '"':
			closing, ok := stringEnd(trimmed, position+1)
			if !ok {
				return nil, &ProtocolEvidenceError{Path: path, Detail: "期望数组", Raw: cloneEvidence(raw, evidence)}
			}
			position = closing
		case '[', '{':
			depth++
		case ']', '}':
			if depth > 0 {
				depth--
				continue
			}
			if element := bytes.TrimSpace(trimmed[start:position]); len(element) > 0 {
				values = append(values, element[:len(element):len(element)])
			}
			return values, nil
		case ',':
			if depth == 0 {
				element := bytes.TrimSpace(trimmed[start:position])
				values = append(values, element[:len(element):len(element)])
				start = position + 1
			}
		}
	}
	return nil, &ProtocolEvidenceError{Path: path, Detail: "期望数组", Raw: cloneEvidence(raw, evidence)}
}

// canonicalInt64 解析不带符号以外修饰、没有前导零、不超过 18 位的 JSON 整数字面量，其余写法返回 false
func canonicalInt64(raw []byte) (int64, bool) {
	digits := raw
	if len(digits) > 0 && digits[0] == '-' {
		digits = digits[1:]
	}
	if len(digits) == 0 || len(digits) > 18 || len(digits) > 1 && digits[0] == '0' {
		return 0, false
	}
	value := int64(0)
	for _, digit := range digits {
		if digit < '0' || digit > '9' {
			return 0, false
		}
		value = value*10 + int64(digit-'0')
	}
	if len(digits) < len(raw) {
		value = -value
	}
	return value, true
}

func rawInt64(raw json.RawMessage, path string, evidence json.RawMessage) (int64, error) {
	if value, ok := canonicalInt64(bytes.TrimSpace(raw)); ok {
		return value, nil
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return 0, &ProtocolEvidenceError{Path: path, Detail: "期望整数", Raw: cloneEvidence(raw, evidence)}
	}
	value, err := strconv.ParseInt(number.String(), 10, 64)
	if err != nil {
		return 0, &ProtocolEvidenceError{Path: path, Detail: "期望整数", Raw: cloneEvidence(raw, evidence)}
	}
	return value, nil
}

func rawFloat64(raw json.RawMessage, path string, evidence json.RawMessage) (float64, error) {
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return 0, &ProtocolEvidenceError{Path: path, Detail: "期望数字", Raw: cloneEvidence(raw, evidence)}
	}
	value, err := strconv.ParseFloat(number.String(), 64)
	if err != nil {
		return 0, &ProtocolEvidenceError{Path: path, Detail: "期望数字", Raw: cloneEvidence(raw, evidence)}
	}
	return value, nil
}

func rawBool(raw json.RawMessage, path string, evidence json.RawMessage) (bool, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("1")) {
		return true, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("0")) {
		return false, nil
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, &ProtocolEvidenceError{Path: path, Detail: "期望布尔值", Raw: cloneEvidence(raw, evidence)}
	}
	return value, nil
}

func rawAt(values []json.RawMessage, index int) json.RawMessage {
	if index >= len(values) {
		return nil
	}
	return values[index]
}

func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func cloneEvidence(primary json.RawMessage, fallback json.RawMessage) json.RawMessage {
	if len(primary) > 0 {
		return append(json.RawMessage(nil), primary...)
	}
	return append(json.RawMessage(nil), fallback...)
}

// FrameDecoder 将 field 1 repeated 帧转换为规范事件
type FrameDecoder struct {
	usage     *Usage
	finished  bool
	frames    int
	lastFrame json.RawMessage
	// continuable 表示请求开启了自动续写
	continuable bool
	// continueAtMaxTokens 表示本轮输出上限低于请求的输出总上限
	continueAtMaxTokens bool
	// latestToken 为已出现的最近一个续写 token
	latestToken string
	// continuation 为本轮结束后下一轮使用的续写 token
	continuation string
	// continuationRequired 表示上游要求续写
	continuationRequired bool
	// safetyRatings 是最近一帧候选的安全评级
	safetyRatings []SafetyRating
	// systemRoleTokens 是请求系统指令的 user 角色计入上游输入用量的 token 数
	systemRoleTokens int64
	// generation 是同一流交错多条生成时保留的第一条生成的标记
	generation string
}

// NewFrameDecoder 创建单次 GenerateContent 的有状态解码器
func NewFrameDecoder() *FrameDecoder {
	return &FrameDecoder{}
}

// Decode 解码一条 repeated 流帧
func (d *FrameDecoder) Decode(raw json.RawMessage) ([]Event, error) {
	if !json.Valid(raw) {
		d.frames++
		d.lastFrame = raw
		return nil, withMethod(&ProtocolEvidenceError{Path: "$[0][]", Detail: "期望数组", Raw: cloneEvidence(raw, raw)}, "GenerateContent")
	}
	return d.decodeValid(raw)
}

// decodeValid 解码已确认是合法 JSON 的帧
func (d *FrameDecoder) decodeValid(raw json.RawMessage) ([]Event, error) {
	d.frames++
	d.lastFrame = raw
	var frameFields, candidateFields [10]json.RawMessage
	var candidateList [1]json.RawMessage
	frame, err := splitArray(raw, "$[0][]", raw, frameFields[:0])
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	if len(frame) == 0 {
		return nil, d.protocolError("$[0][]", "空流帧", raw)
	}
	if isJSONNull(frame[0]) {
		if feedbackRaw := rawAt(frame, 1); !isJSONNull(feedbackRaw) {
			feedback, err := decodePromptFeedback(feedbackRaw, raw)
			if err != nil {
				return nil, err
			}
			if usageRaw := rawAt(frame, 2); !isJSONNull(usageRaw) {
				usage, complete, err := decodeUsage(usageRaw, raw)
				if err != nil {
					return nil, err
				}
				if complete {
					usage = excludeSystemRole(usage, d.systemRoleTokens)
					feedback.Usage = &usage
				}
			}
			return nil, feedback
		}
		return nil, nil
	}
	var generation []json.RawMessage
	if json.Unmarshal(rawAt(frame, 4), &generation) == nil && len(generation) > 0 {
		if d.generation == "" {
			d.generation = string(generation[0])
		} else if string(generation[0]) != d.generation {
			return nil, nil
		}
	}
	candidates, err := splitArray(frame[0], "$[0][][0]", raw, candidateList[:0])
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	if len(candidates) != 1 {
		return nil, d.protocolError("$[0][][0]", "候选数量不是现场确认的 1", raw)
	}
	candidate, err := splitArray(candidates[0], "$[0][][0][0]", raw, candidateFields[:0])
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	finishRaw := rawAt(candidate, 1)
	var turnToken string
	_ = json.Unmarshal(rawAt(frame, 7), &turnToken)
	frameToken := ""
	if d.continuable {
		_ = json.Unmarshal(rawAt(candidate, 8), &frameToken)
		if frameToken != "" {
			d.latestToken = frameToken
		}
	}
	events := make([]Event, 0, 1)
	if len(candidate) > 0 && !isJSONNull(candidate[0]) {
		if events, err = d.decodeContent(events, candidate[0], raw); err != nil {
			return nil, err
		}
	}
	if citationsRaw := rawAt(candidate, 6); !isJSONNull(citationsRaw) {
		citations, err := decodeCitations(citationsRaw, raw)
		if err != nil {
			return nil, err
		}
		for index := range citations {
			citation := citations[index]
			events = append(events, Event{Kind: EventCitation, Citation: &citation})
		}
	}
	if groundingRaw := rawAt(candidate, 7); !isJSONNull(groundingRaw) {
		grounding, err := decodeGroundingMetadata(groundingRaw, "$[0][][0][0][7]", raw)
		if err != nil {
			return nil, err
		}
		events = append(events, Event{Kind: EventGrounding, Grounding: &grounding})
	}
	if ratingsRaw := rawAt(candidate, 4); !isJSONNull(ratingsRaw) {
		if d.safetyRatings, err = decodeSafetyRatings(ratingsRaw, "$[0][][0][0][4]", raw); err != nil {
			return nil, err
		}
	}
	var frameUsage *Usage
	if usageRaw := rawAt(frame, 2); !isJSONNull(usageRaw) {
		usage, complete, err := decodeUsage(usageRaw, raw)
		if err != nil {
			return nil, err
		}
		if complete {
			usage = excludeSystemRole(usage, d.systemRoleTokens)
			d.usage = &usage
			frameUsage = &usage
		}
	}
	if !isJSONNull(finishRaw) {
		finishCode, err := rawInt64(finishRaw, "$[0][][0][0][1]", raw)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
		if d.continuable && (finishCode == 22 || finishCode == 2 && frameToken != "" && d.continueAtMaxTokens) {
			d.continuationRequired = true
			d.continuation = d.latestToken
			d.finished = true
			return withFrame(events, turnToken, frameUsage), nil
		}
		finishReason := decodeFinishReason(finishCode)
		var finishMessage string
		_ = json.Unmarshal(rawAt(candidate, 3), &finishMessage)
		if !d.finished {
			for index := range events {
				events[index].FinishFrame = true
			}
			if d.usage != nil {
				usage := *d.usage
				events = append(events, Event{Kind: EventUsage, Usage: &usage})
			}
			events = append(events, Event{Kind: EventFinish, FinishReason: finishReason, FinishMessage: finishMessage, SafetyRatings: d.safetyRatings})
			d.finished = true
		}
	}
	return withFrame(events, turnToken, frameUsage), nil
}

// withFrame 把流帧 field 8 的轮次令牌、令牌中的 responseId 与该帧用量写入该帧的全部事件
func withFrame(events []Event, token string, usage *Usage) []Event {
	responseID := turnResponseID(token)
	for index := range events {
		events[index].TurnToken = token
		events[index].ResponseID = responseID
		events[index].FrameUsage = usage
	}
	return events
}

// turnResponseID 返回轮次令牌 v1_ 之后 Base64 protobuf 的 field 2，即该响应的 responseId
func turnResponseID(token string) string {
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, "v1_"))
	if err != nil {
		return ""
	}
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 || tag&7 != 2 {
			return ""
		}
		size, m := binary.Uvarint(data[n:])
		if m <= 0 || size > uint64(len(data)-n-m) {
			return ""
		}
		value := data[n+m : n+m+int(size)]
		if tag>>3 == 2 {
			return string(value)
		}
		data = data[n+m+int(size):]
	}
	return ""
}

// excludeSystemRole 从上游用量的输入、总量与 TEXT 输入模态中减去系统指令的角色 token
func excludeSystemRole(usage Usage, tokens int64) Usage {
	usage.InputTokens -= tokens
	usage.TotalTokens -= tokens
	if usage.Details != nil {
		details := *usage.Details
		details.PromptTokensDetails = subtractTextTokens(details.PromptTokensDetails, tokens)
		usage.Details = &details
	}
	return usage
}

func decodePromptFeedback(raw json.RawMessage, evidence json.RawMessage) (*PromptFeedbackError, error) {
	feedback, err := splitArray(raw, "$[0][][1]", evidence, nil)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	reason, err := rawInt64(rawAt(feedback, 0), "$[0][][1][0]", evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	var message string
	_ = json.Unmarshal(rawAt(feedback, 2), &message)
	var ratings []SafetyRating
	if ratingsRaw := rawAt(feedback, 1); !isJSONNull(ratingsRaw) {
		if ratings, err = decodeSafetyRatings(ratingsRaw, "$[0][][1][1]", evidence); err != nil {
			return nil, err
		}
	}
	return &PromptFeedbackError{Reason: decodePromptBlockReason(reason), Message: message, SafetyRatings: ratings, Raw: append(json.RawMessage(nil), raw...)}, nil
}

func decodePromptBlockReason(reason int64) string {
	switch reason {
	case 0:
		return "unspecified"
	case 1:
		return "safety"
	case 2:
		return "other"
	case 3:
		return "blocklist"
	case 4:
		return "prohibited_content"
	case 5:
		return "image_safety"
	default:
		return fmt.Sprintf("provider_%d", reason)
	}
}

func decodeFinishReason(code int64) string {
	switch code {
	case 0:
		return "unspecified"
	case 1:
		return "stop"
	case 2:
		return "max_tokens"
	case 3:
		return "safety"
	case 4:
		return "recitation"
	case 5:
		return "other"
	case 6:
		return "language"
	case 7:
		return "blocklist"
	case 8:
		return "prohibited_content"
	case 9:
		return "spii"
	case 10:
		return "malformed_function_call"
	case 11:
		return "image_safety"
	case 12:
		return "unexpected_tool_call"
	case 13:
		return "too_many_tool_calls"
	case 14:
		return "image_prohibited_content"
	case 15:
		return "image_other"
	case 16:
		return "no_image"
	case 17:
		return "image_recitation"
	case 18:
		return "missing_thought_signature"
	case 19:
		return "malformed_response"
	case 22:
		return "continuation"
	default:
		return fmt.Sprintf("provider_%d", code)
	}
}

// End 校验流已经出现正常完成帧
func (d *FrameDecoder) End() error {
	if d.continuationRequired && d.continuation == "" {
		return d.protocolError("$[0][][0][0][8]", "上游要求续写但响应没有续写 token", d.lastFrame)
	}
	if d.finished {
		return nil
	}
	return &StreamInterruptedError{Method: "GenerateContent", Frames: d.frames, Err: errMissingFinishFrame}
}

// decodeContent 把候选内容各 part 的事件追加到 events
func (d *FrameDecoder) decodeContent(events []Event, raw json.RawMessage, evidence json.RawMessage) ([]Event, error) {
	var contentFields [2]json.RawMessage
	var partList [4]json.RawMessage
	content, err := splitArray(raw, "$[0][][0][0][0]", evidence, contentFields[:0])
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	if len(content) == 0 {
		return events, nil
	}
	role, err := rawString(rawAt(content, 1), "$[0][][0][0][0][1]", evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	if role != "model" {
		return nil, d.protocolError("$[0][][0][0][0][1]", "响应角色不是 model", rawAt(content, 1))
	}
	partsRaw := rawAt(content, 0)
	if isJSONNull(partsRaw) {
		return events, nil
	}
	parts, err := splitArray(partsRaw, "$[0][][0][0][0][0]", evidence, partList[:0])
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	for index, partRaw := range parts {
		if events, err = d.decodePart(events, partRaw, fmt.Sprintf("$[0][][0][0][0][0][%d]", index), evidence); err != nil {
			return nil, err
		}
	}
	return events, nil
}

// decodePart 把一个 part 的事件追加到 events
func (d *FrameDecoder) decodePart(events []Event, raw json.RawMessage, path string, evidence json.RawMessage) ([]Event, error) {
	var fields [16]json.RawMessage
	part, err := splitArray(raw, path, evidence, fields[:0])
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	thought := false
	if thoughtRaw := rawAt(part, 12); !isJSONNull(thoughtRaw) {
		thought, err = rawBool(thoughtRaw, path+"[12]", raw)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
	}
	signature := ""
	if signatureRaw := rawAt(part, 14); !isJSONNull(signatureRaw) {
		signature, err = rawString(signatureRaw, path+"[14]", raw)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
	}
	start := len(events)
	textEvent := -1
	if textRaw := rawAt(part, 1); !isJSONNull(textRaw) {
		text, err := rawString(textRaw, path+"[1]", raw)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
		if text != "" {
			kind := EventText
			if thought {
				kind = EventReasoning
			}
			events = append(events, Event{Kind: kind, Part: Part{Text: text, Thought: thought, ThoughtSignature: signature}})
			if kind == EventText {
				textEvent = len(events) - 1
			}
		}
	}
	if inlineRaw := rawAt(part, 2); !isJSONNull(inlineRaw) {
		media, err := decodeInlineMedia(inlineRaw, path+"[2]", raw)
		if err != nil {
			return nil, err
		}
		events = append(events, mediaEvent(Part{InlineData: &media, Thought: thought, ThoughtSignature: signature}))
	}
	if codeRaw := rawAt(part, 7); !isJSONNull(codeRaw) {
		code, err := decodeExecutableCode(codeRaw, path+"[7]", raw)
		if err != nil {
			return nil, err
		}
		events = append(events, Event{Kind: EventExecutableCode, Part: Part{ExecutableCode: &code, ThoughtSignature: signature}})
	}
	if resultRaw := rawAt(part, 8); !isJSONNull(resultRaw) {
		result, err := decodeCodeExecutionResult(resultRaw, path+"[8]", raw)
		if err != nil {
			return nil, err
		}
		events = append(events, Event{Kind: EventCodeExecutionResult, Part: Part{CodeExecutionResult: &result, ThoughtSignature: signature}})
	}
	if callRaw := rawAt(part, 10); !isJSONNull(callRaw) {
		call, err := decodeFunctionCall(callRaw, path+"[10]", raw)
		if err != nil {
			return nil, err
		}
		call.ThoughtSignature = signature
		events = append(events, Event{Kind: EventToolCall, Part: Part{FunctionCall: &call, ThoughtSignature: signature}})
	}
	if transcriptRaw := rawAt(part, 22); !isJSONNull(transcriptRaw) {
		transcript, err := decodeTranscriptMetadata(transcriptRaw, path+"[22]", raw)
		if err != nil {
			return nil, err
		}
		if textEvent >= 0 && events[textEvent].Text == transcript.Text {
			events[textEvent].Transcript = &transcript
		} else {
			events = append(events, Event{
				Kind: EventText, Part: Part{Text: transcript.Text, Transcript: &transcript, ThoughtSignature: signature},
			})
		}
	}
	for _, field := range []struct {
		index int
		kind  EventKind
	}{{25, EventServerToolCall}, {26, EventServerToolResponse}} {
		if value := rawAt(part, field.index); !isJSONNull(value) {
			step, err := decodeServerToolStep(value, fmt.Sprintf("%s[%d]", path, field.index), raw)
			if err != nil {
				return nil, err
			}
			event := Event{Kind: field.kind, Part: Part{ThoughtSignature: signature}}
			if field.kind == EventServerToolCall {
				event.ToolCall = step
			} else {
				event.ToolResponse = step
			}
			events = append(events, event)
			if field.kind == EventServerToolResponse && step.Type == "URL_CONTEXT" {
				grounding, err := urlContextGrounding(step, fmt.Sprintf("%s[%d]", path, field.index), raw)
				if err != nil {
					return nil, err
				}
				events = append(events, Event{Kind: EventGrounding, Grounding: grounding})
			}
		}
	}
	if len(events) == start && signature != "" {
		events = append(events, Event{Kind: EventThoughtSignature, Part: Part{ThoughtSignature: signature}})
	}
	return events, nil
}

func decodeCitations(raw json.RawMessage, evidence json.RawMessage) ([]Citation, error) {
	metadata, err := splitArray(raw, "$[0][][0][0][6]", evidence, nil)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	entriesRaw := rawAt(metadata, 0)
	if isJSONNull(entriesRaw) {
		return nil, nil
	}
	entries, err := splitArray(entriesRaw, "$[0][][0][0][6][0]", evidence, nil)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	citations := make([]Citation, 0, len(entries))
	for index, entryRaw := range entries {
		path := fmt.Sprintf("$[0][][0][0][6][0][%d]", index)
		entry, err := splitArray(entryRaw, path, evidence, nil)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
		url, err := rawString(rawAt(entry, 2), path+"[2]", evidence)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
		title := ""
		if titleRaw := rawAt(entry, 3); !isJSONNull(titleRaw) {
			title, err = rawString(titleRaw, path+"[3]", evidence)
			if err != nil {
				return nil, withMethod(err, "GenerateContent")
			}
		}
		citations = append(citations, Citation{URL: url, Title: title})
	}
	return citations, nil
}

func decodeUsage(raw json.RawMessage, evidence json.RawMessage) (Usage, bool, error) {
	var fields [10]json.RawMessage
	values, err := splitArray(raw, "$[0][][2]", evidence, fields[:0])
	if err != nil {
		return Usage{}, false, withMethod(err, "GenerateContent")
	}
	if isJSONNull(rawAt(values, 0)) || isJSONNull(rawAt(values, 2)) {
		return Usage{}, false, nil
	}
	input, err := rawInt64(values[0], "$[0][][2][0]", raw)
	if err != nil {
		return Usage{}, false, withMethod(err, "GenerateContent")
	}
	output := int64(0)
	outputMissing := isJSONNull(values[1])
	if !outputMissing {
		output, err = rawInt64(values[1], "$[0][][2][1]", raw)
		if err != nil {
			return Usage{}, false, withMethod(err, "GenerateContent")
		}
	}
	total, err := rawInt64(values[2], "$[0][][2][2]", raw)
	if err != nil {
		return Usage{}, false, withMethod(err, "GenerateContent")
	}
	cached := int64(0)
	if cachedRaw := rawAt(values, 3); !isJSONNull(cachedRaw) {
		cached, err = rawInt64(cachedRaw, "$[0][][2][3]", raw)
		if err != nil {
			return Usage{}, false, withMethod(err, "GenerateContent")
		}
	}
	reasoning := int64(0)
	toolTokens := int64(0)
	if toolRaw := rawAt(values, 7); !isJSONNull(toolRaw) {
		toolTokens, err = rawInt64(toolRaw, "$[0][][2][7]", raw)
		if err != nil {
			return Usage{}, false, withMethod(err, "GenerateContent")
		}
	}
	if reasoningRaw := rawAt(values, 9); !isJSONNull(reasoningRaw) {
		reasoning, err = rawInt64(reasoningRaw, "$[0][][2][9]", raw)
		if err != nil {
			return Usage{}, false, withMethod(err, "GenerateContent")
		}
	}
	usage := Usage{
		InputTokens: input, CachedTokens: cached, OutputTokens: output, ReasoningTokens: reasoning,
		ToolTokens: toolTokens, TotalTokens: total, OutputTokensMissing: outputMissing,
	}
	var details UsageDetails
	for index, target := range []*[]ModalityTokenCount{&details.PromptTokensDetails, &details.CacheTokensDetails, &details.CandidatesTokensDetails, nil, &details.ToolUsePromptTokensDetails} {
		if target == nil {
			continue
		}
		if *target, err = decodeModalityTokenCounts(rawAt(values, index+4), usageDetailPaths[index], raw); err != nil {
			return Usage{}, false, withMethod(err, "GenerateContent")
		}
	}
	if details.present() {
		usage.Details = &details
	}
	return usage, true, nil
}

// usageDetailPaths 是 usageMetadata 中各模态明细字段的位置
var usageDetailPaths = [...]string{"$[0][][2][4]", "$[0][][2][5]", "$[0][][2][6]", "$[0][][2][7]", "$[0][][2][8]"}

// evidenceAt 把 err 中协议证据错误的位置设为 path 后返回 err
func evidenceAt(err error, path string) error {
	var evidence *ProtocolEvidenceError
	if errors.As(err, &evidence) {
		evidence.Path = path
	}
	return err
}

// modalityNames 是 ModalityTokenCount.modality 的枚举名
var modalityNames = map[int64]string{0: "MODALITY_UNSPECIFIED", 1: "TEXT", 2: "IMAGE", 3: "VIDEO", 4: "AUDIO", 5: "DOCUMENT"}

// decodeModalityTokenCounts 解码 repeated ModalityTokenCount 的 [modality, token_count] 数组，字段为空时返回 nil
func decodeModalityTokenCounts(raw json.RawMessage, path string, evidence json.RawMessage) ([]ModalityTokenCount, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	var list [4]json.RawMessage
	items, err := splitArray(raw, path, evidence, list[:0])
	if err != nil {
		return nil, err
	}
	counts := make([]ModalityTokenCount, 0, len(items))
	for index, item := range items {
		var pair [2]json.RawMessage
		fields, err := splitArray(item, "", evidence, pair[:0])
		if err != nil {
			return nil, evidenceAt(err, fmt.Sprintf("%s[%d]", path, index))
		}
		var code, count int64
		if value := rawAt(fields, 0); !isJSONNull(value) {
			if code, err = rawInt64(value, "", evidence); err != nil {
				return nil, evidenceAt(err, fmt.Sprintf("%s[%d][0]", path, index))
			}
		}
		if value := rawAt(fields, 1); !isJSONNull(value) {
			if count, err = rawInt64(value, "", evidence); err != nil {
				return nil, evidenceAt(err, fmt.Sprintf("%s[%d][1]", path, index))
			}
		}
		name, ok := modalityNames[code]
		if !ok {
			return nil, &ProtocolEvidenceError{Path: fmt.Sprintf("%s[%d][0]", path, index), Detail: fmt.Sprintf("未识别的 modality %d", code), Raw: evidence}
		}
		counts = append(counts, ModalityTokenCount{Modality: name, TokenCount: count})
	}
	return counts, nil
}

func (d *FrameDecoder) protocolError(path string, detail string, raw json.RawMessage) error {
	return &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: detail, Raw: append(json.RawMessage(nil), raw...)}
}

// DecodeGenerateStream 按网络到达顺序解码 GenerateContent repeated 帧
func DecodeGenerateStream(source io.Reader, decoder *FrameDecoder, emit func(Event) error) error {
	return decodeGenerateItems(source, func(raw json.RawMessage) error {
		events, err := decoder.decodeValid(raw)
		if err != nil {
			return err
		}
		for _, event := range events {
			if err := emit(event); err != nil {
				return err
			}
		}
		return nil
	})
}

// interactionStatusHTTP 把流尾 google.rpc 状态码换算为 HTTP 状态
var interactionStatusHTTP = map[int64]int{
	3: http.StatusBadRequest, 4: http.StatusGatewayTimeout, 5: http.StatusNotFound, 7: http.StatusForbidden,
	8: http.StatusTooManyRequests, 9: http.StatusBadRequest, 13: http.StatusInternalServerError,
	14: http.StatusServiceUnavailable, 16: http.StatusUnauthorized,
}

func decodeInlineMedia(raw json.RawMessage, path string, evidence json.RawMessage) (Blob, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return Blob{}, withMethod(err, "GenerateContent")
	}
	if len(values) < 2 {
		return Blob{}, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: "inline media 字段不足", Raw: raw}
	}
	mime, err := rawString(values[0], path+"[0]", raw)
	if err != nil {
		return Blob{}, withMethod(err, "GenerateContent")
	}
	encoded, err := rawString(values[1], path+"[1]", raw)
	if err != nil {
		return Blob{}, withMethod(err, "GenerateContent")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return Blob{}, &ProtocolEvidenceError{Method: "GenerateContent", Path: path + "[1]", Detail: "inline media 不是有效 Base64", Raw: raw}
	}
	return Blob{MIME: mime, Data: data}, nil
}

func withMethod(err error, method string) error {
	if evidence, ok := err.(*ProtocolEvidenceError); ok {
		copy := *evidence
		copy.Method = method
		return &copy
	}
	return err
}

// mediaEvent 返回媒体 Part 的事件：思考过程中的草图属于思考内容
func mediaEvent(part Part) Event {
	if part.Thought {
		return Event{Kind: EventReasoning, Part: part}
	}
	return Event{Kind: EventMedia, Part: part}
}

// subtractTextTokens 返回 TEXT 模态减去 tokens 后的模态细分
func subtractTextTokens(details []ModalityTokenCount, tokens int64) []ModalityTokenCount {
	result := slices.Clone(details)
	for index := range result {
		if result[index].Modality == "TEXT" {
			result[index].TokenCount -= tokens
		}
	}
	return result
}

// stringEnd 返回从 from 开始的 JSON 字符串内容之后结束引号的位置：前面连续反斜杠为偶数个的引号
func stringEnd(body []byte, from int) (int, bool) {
	for from <= len(body) {
		quote := bytes.IndexByte(body[from:], '"')
		if quote < 0 {
			return 0, false
		}
		quote += from
		escapes := 0
		for escapes < quote-from && body[quote-1-escapes] == '\\' {
			escapes++
		}
		if escapes%2 == 0 {
			return quote, true
		}
		from = quote + 1
	}
	return 0, false
}

// harmCategories 为 Gemini API 安全类别名与 wire 编号，前四个是官网运行设置的类别
var harmCategories = []struct {
	name string
	code int64
}{
	{"HARM_CATEGORY_HARASSMENT", 7},
	{"HARM_CATEGORY_HATE_SPEECH", 8},
	{"HARM_CATEGORY_SEXUALLY_EXPLICIT", 9},
	{"HARM_CATEGORY_DANGEROUS_CONTENT", 10},
	{"HARM_CATEGORY_CIVIC_INTEGRITY", 11},
}

// harmProbabilities 为 SafetyRating.probability 的 wire 编号与 Gemini API 枚举名
var harmProbabilities = []string{"HARM_PROBABILITY_UNSPECIFIED", "NEGLIGIBLE", "LOW", "MEDIUM", "HIGH"}

// decodeSafetyRatings 解码 repeated SafetyRating：category、probability、blocked 位于 field 3、4、5
func decodeSafetyRatings(raw json.RawMessage, path string, evidence json.RawMessage) ([]SafetyRating, error) {
	items, err := rawArray(raw, path, evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	ratings := make([]SafetyRating, 0, len(items))
	for index, item := range items {
		fields, err := rawArray(item, fmt.Sprintf("%s[%d]", path, index), evidence)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
		rating := SafetyRating{Category: "HARM_CATEGORY_UNSPECIFIED", Probability: harmProbabilities[0]}
		if value := rawAt(fields, 2); !isJSONNull(value) {
			code, err := rawInt64(value, fmt.Sprintf("%s[%d][2]", path, index), evidence)
			if err != nil {
				return nil, withMethod(err, "GenerateContent")
			}
			rating.Category = fmt.Sprintf("HARM_CATEGORY_%d", code)
			for _, category := range harmCategories {
				if category.code == code {
					rating.Category = category.name
				}
			}
		}
		if value := rawAt(fields, 3); !isJSONNull(value) {
			code, err := rawInt64(value, fmt.Sprintf("%s[%d][3]", path, index), evidence)
			if err != nil {
				return nil, withMethod(err, "GenerateContent")
			}
			if code >= 0 && code < int64(len(harmProbabilities)) {
				rating.Probability = harmProbabilities[code]
			}
		}
		_ = json.Unmarshal(rawAt(fields, 4), &rating.Blocked)
		ratings = append(ratings, rating)
	}
	return ratings, nil
}

// serverToolTypes 是 Playground ToolCall 与 ToolResponse field 1 的工具类型编号，MCP 调用为 CUSTOM，MCP 结果不带类型
var serverToolTypes = map[string]int64{"": 0, "CUSTOM": 1, "GOOGLE_SEARCH_WEB": 2, "URL_CONTEXT": 3, "GOOGLE_MAPS": 8, "MEDIA_PROCESSING": 13}

// urlContextGrounding 返回 URL context 工具结果中各网址的读取结果
func urlContextGrounding(step *ServerToolStep, path string, evidence json.RawMessage) (*GroundingMetadata, error) {
	var data struct {
		URLMetadata []struct {
			RetrievedURL string `json:"retrieved_url"`
			Status       string `json:"url_retrieval_status"`
		} `json:"url_metadata"`
	}
	if err := json.Unmarshal(step.Data, &data); err != nil {
		return nil, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: "URL context 结果不是 url_metadata 对象", Raw: evidence}
	}
	grounding := &GroundingMetadata{}
	for _, item := range data.URLMetadata {
		grounding.URLContext = append(grounding.URLContext, URLMetadata{RetrievedURL: item.RetrievedURL, Status: item.Status})
	}
	return grounding, nil
}

// decodeServerToolStep 解码 ToolCall 或 ToolResponse
func decodeServerToolStep(raw json.RawMessage, path string, evidence json.RawMessage) (*ServerToolStep, error) {
	fields, err := rawArray(raw, path, evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	var code int64
	if value := rawAt(fields, 0); !isJSONNull(value) {
		if code, err = rawInt64(value, path+"[0]", evidence); err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
	}
	step := &ServerToolStep{}
	known := false
	for name, value := range serverToolTypes {
		if value == code {
			step.Type, known = name, true
		}
	}
	if !known {
		return nil, &ProtocolEvidenceError{Method: "GenerateContent", Path: path + "[0]", Detail: fmt.Sprintf("未识别的服务端工具类型 %d", code), Raw: cloneRaw(evidence)}
	}
	if value := rawAt(fields, 1); !isJSONNull(value) {
		if step.Name, err = rawString(value, path+"[1]", evidence); err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
	}
	if value := rawAt(fields, 2); !isJSONNull(value) {
		if step.Data, err = decodeWireStruct(value, path+"[2]", evidence); err != nil {
			return nil, err
		}
	}
	if value := rawAt(fields, 3); !isJSONNull(value) {
		if step.ID, err = rawString(value, path+"[3]", evidence); err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
	}
	return step, nil
}

type stopSequenceMatcher struct {
	sequences []string
	prefixes  []string
	pending   string
}

func newStopSequenceMatcher(sequences []string) *stopSequenceMatcher {
	matcher := &stopSequenceMatcher{}
	seenSequences := make(map[string]struct{}, len(sequences))
	seenPrefixes := make(map[string]struct{})
	for _, sequence := range sequences {
		if sequence == "" {
			continue
		}
		if _, exists := seenSequences[sequence]; !exists {
			seenSequences[sequence] = struct{}{}
			matcher.sequences = append(matcher.sequences, sequence)
		}
		for index := range sequence {
			if index == 0 {
				continue
			}
			prefix := sequence[:index]
			if _, exists := seenPrefixes[prefix]; exists {
				continue
			}
			seenPrefixes[prefix] = struct{}{}
			matcher.prefixes = append(matcher.prefixes, prefix)
		}
	}
	if len(matcher.sequences) == 0 {
		return nil
	}
	sort.Slice(matcher.prefixes, func(left int, right int) bool {
		return len(matcher.prefixes[left]) > len(matcher.prefixes[right])
	})
	return matcher
}

func (matcher *stopSequenceMatcher) write(text string) (string, string) {
	combined := matcher.pending + text
	matcher.pending = ""
	matchIndex := -1
	matched := ""
	for _, sequence := range matcher.sequences {
		index := strings.Index(combined, sequence)
		if index < 0 {
			continue
		}
		if matchIndex < 0 || index < matchIndex || (index == matchIndex && len(sequence) < len(matched)) {
			matchIndex = index
			matched = sequence
		}
	}
	if matchIndex >= 0 {
		return combined[:matchIndex], matched
	}
	for _, prefix := range matcher.prefixes {
		if strings.HasSuffix(combined, prefix) {
			matcher.pending = prefix
			return strings.TrimSuffix(combined, prefix), ""
		}
	}
	return combined, ""
}

func (matcher *stopSequenceMatcher) flush() string {
	pending := matcher.pending
	matcher.pending = ""
	return pending
}

func (matcher *stopSequenceMatcher) boundary(kind EventKind) string {
	if matcher == nil || kind == EventText || kind == EventUsage {
		return ""
	}
	return matcher.flush()
}

func decodeExecutableCode(raw json.RawMessage, path string, evidence json.RawMessage) (ExecutableCode, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return ExecutableCode{}, withMethod(err, "GenerateContent")
	}
	if len(values) < 2 {
		return ExecutableCode{}, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: "executable code 字段不足", Raw: raw}
	}
	languageCode, err := rawInt64(values[0], path+"[0]", evidence)
	if err != nil {
		return ExecutableCode{}, withMethod(err, "GenerateContent")
	}
	language, ok := map[int64]string{0: "LANGUAGE_UNSPECIFIED", 1: "PYTHON"}[languageCode]
	if !ok {
		return ExecutableCode{}, &ProtocolEvidenceError{Method: "GenerateContent", Path: path + "[0]", Detail: fmt.Sprintf("未识别的 executable code language %d", languageCode), Raw: raw}
	}
	code, err := rawString(values[1], path+"[1]", evidence)
	if err != nil {
		return ExecutableCode{}, withMethod(err, "GenerateContent")
	}
	return ExecutableCode{Language: language, Code: code}, nil
}

func decodeCodeExecutionResult(raw json.RawMessage, path string, evidence json.RawMessage) (CodeExecutionResult, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return CodeExecutionResult{}, withMethod(err, "GenerateContent")
	}
	if len(values) == 0 {
		return CodeExecutionResult{}, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: "code execution result 字段不足", Raw: raw}
	}
	outcomeCode, err := rawInt64(values[0], path+"[0]", evidence)
	if err != nil {
		return CodeExecutionResult{}, withMethod(err, "GenerateContent")
	}
	outcome, ok := map[int64]string{
		0: "OUTCOME_UNSPECIFIED",
		1: "OUTCOME_OK",
		2: "OUTCOME_FAILED",
		3: "OUTCOME_DEADLINE_EXCEEDED",
	}[outcomeCode]
	if !ok {
		return CodeExecutionResult{}, &ProtocolEvidenceError{Method: "GenerateContent", Path: path + "[0]", Detail: fmt.Sprintf("未识别的 code execution outcome %d", outcomeCode), Raw: raw}
	}
	result := CodeExecutionResult{Outcome: outcome}
	if valueRaw := rawAt(values, 1); !isJSONNull(valueRaw) {
		result.Output, err = rawString(valueRaw, path+"[1]", evidence)
		if err != nil {
			return CodeExecutionResult{}, withMethod(err, "GenerateContent")
		}
	}
	return result, nil
}

func decodeGroundingMetadata(raw json.RawMessage, path string, evidence json.RawMessage) (GroundingMetadata, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return GroundingMetadata{}, withMethod(err, "GenerateContent")
	}
	metadata := GroundingMetadata{}
	if entryRaw := rawAt(values, 0); !isJSONNull(entryRaw) {
		entry, err := decodeSearchEntryPoint(entryRaw, path+"[0]", evidence)
		if err != nil {
			return GroundingMetadata{}, err
		}
		metadata.SearchEntryPoint = &entry
	}
	if chunksRaw := rawAt(values, 1); !isJSONNull(chunksRaw) {
		metadata.Chunks, err = decodeGroundingChunks(chunksRaw, path+"[1]", evidence)
		if err != nil {
			return GroundingMetadata{}, err
		}
	}
	if supportsRaw := rawAt(values, 2); !isJSONNull(supportsRaw) {
		metadata.Supports, err = decodeGroundingSupports(supportsRaw, path+"[2]", evidence)
		if err != nil {
			return GroundingMetadata{}, err
		}
	}
	if retrievalRaw := rawAt(values, 3); !isJSONNull(retrievalRaw) {
		retrieval, err := rawArray(retrievalRaw, path+"[3]", evidence)
		if err != nil {
			return GroundingMetadata{}, withMethod(err, "GenerateContent")
		}
		if scoreRaw := rawAt(retrieval, 1); !isJSONNull(scoreRaw) {
			score, err := rawFloat64(scoreRaw, path+"[3][1]", evidence)
			if err != nil {
				return GroundingMetadata{}, withMethod(err, "GenerateContent")
			}
			metadata.DynamicRetrievalScore = &score
		}
	}
	for fieldIndex, target := range map[int]*[]string{4: &metadata.WebSearchQueries, 5: &metadata.ImageSearchQueries} {
		queriesRaw := rawAt(values, fieldIndex)
		if isJSONNull(queriesRaw) {
			continue
		}
		queryPath := fmt.Sprintf("%s[%d]", path, fieldIndex)
		queries, err := rawArray(queriesRaw, queryPath, evidence)
		if err != nil {
			return GroundingMetadata{}, withMethod(err, "GenerateContent")
		}
		*target = make([]string, 0, len(queries))
		for index, queryRaw := range queries {
			query, err := rawString(queryRaw, fmt.Sprintf("%s[%d]", queryPath, index), evidence)
			if err != nil {
				return GroundingMetadata{}, withMethod(err, "GenerateContent")
			}
			if !slices.Contains(*target, query) {
				*target = append(*target, query)
			}
		}
	}
	if tokenRaw := rawAt(values, 6); !isJSONNull(tokenRaw) {
		metadata.MapsWidgetContextToken, err = rawString(tokenRaw, path+"[6]", evidence)
		if err != nil {
			return GroundingMetadata{}, withMethod(err, "GenerateContent")
		}
	}
	return metadata, nil
}

func decodeSearchEntryPoint(raw json.RawMessage, path string, evidence json.RawMessage) (SearchEntryPoint, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return SearchEntryPoint{}, withMethod(err, "GenerateContent")
	}
	entry := SearchEntryPoint{}
	if renderedRaw := rawAt(values, 0); !isJSONNull(renderedRaw) {
		entry.RenderedContent, err = rawString(renderedRaw, path+"[0]", evidence)
		if err != nil {
			return SearchEntryPoint{}, withMethod(err, "GenerateContent")
		}
	}
	if blobRaw := rawAt(values, 1); !isJSONNull(blobRaw) {
		entry.SDKBlob, err = rawString(blobRaw, path+"[1]", evidence)
		if err != nil {
			return SearchEntryPoint{}, withMethod(err, "GenerateContent")
		}
	}
	return entry, nil
}

func decodeGroundingChunks(raw json.RawMessage, path string, evidence json.RawMessage) ([]GroundingChunk, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	chunks := make([]GroundingChunk, 0, len(values))
	for index, rawChunk := range values {
		chunkPath := fmt.Sprintf("%s[%d]", path, index)
		chunk, err := decodeGroundingChunk(rawChunk, chunkPath, evidence)
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, chunk)
	}
	return chunks, nil
}

func decodeGroundingChunk(raw json.RawMessage, path string, evidence json.RawMessage) (GroundingChunk, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return GroundingChunk{}, withMethod(err, "GenerateContent")
	}
	variant := -1
	for index := 0; index < 3; index++ {
		if !isJSONNull(rawAt(values, index)) {
			if variant >= 0 {
				return GroundingChunk{}, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: "grounding chunk 同时设置多个来源", Raw: raw}
			}
			variant = index
		}
	}
	if variant < 0 {
		return GroundingChunk{}, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: "grounding chunk 缺少来源", Raw: raw}
	}
	fields, err := rawArray(values[variant], fmt.Sprintf("%s[%d]", path, variant), evidence)
	if err != nil {
		return GroundingChunk{}, withMethod(err, "GenerateContent")
	}
	chunk := GroundingChunk{Source: []string{"web", "image", "maps"}[variant]}
	stringFields := []*string{&chunk.URI, &chunk.Title, &chunk.Text, &chunk.PlaceID}
	if chunk.Source == "image" {

		stringFields = []*string{&chunk.URI, &chunk.Domain}
	}
	for index := 0; index < len(stringFields) && index < len(fields); index++ {
		if isJSONNull(fields[index]) {
			continue
		}
		value, err := rawString(fields[index], fmt.Sprintf("%s[%d][%d]", path, variant, index), evidence)
		if err != nil {
			return GroundingChunk{}, withMethod(err, "GenerateContent")
		}
		*stringFields[index] = value
	}
	return chunk, nil
}

func decodeGroundingSupports(raw json.RawMessage, path string, evidence json.RawMessage) ([]GroundingSupport, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	supports := make([]GroundingSupport, 0, len(values))
	for index, supportRaw := range values {
		supportPath := fmt.Sprintf("%s[%d]", path, index)
		fields, err := rawArray(supportRaw, supportPath, evidence)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
		support := GroundingSupport{}
		if segmentRaw := rawAt(fields, 0); !isJSONNull(segmentRaw) {
			support.Segment, err = decodeGroundingSegment(segmentRaw, supportPath+"[0]", evidence)
			if err != nil {
				return nil, err
			}
		}
		if indicesRaw := rawAt(fields, 1); !isJSONNull(indicesRaw) {
			indices, err := rawArray(indicesRaw, supportPath+"[1]", evidence)
			if err != nil {
				return nil, withMethod(err, "GenerateContent")
			}
			support.ChunkIndices = make([]int, 0, len(indices))
			for valueIndex, indexRaw := range indices {
				value, err := rawInt64(indexRaw, fmt.Sprintf("%s[1][%d]", supportPath, valueIndex), evidence)
				if err != nil {
					return nil, withMethod(err, "GenerateContent")
				}
				support.ChunkIndices = append(support.ChunkIndices, int(value))
			}
		}
		if scoresRaw := rawAt(fields, 2); !isJSONNull(scoresRaw) {
			scores, err := rawArray(scoresRaw, supportPath+"[2]", evidence)
			if err != nil {
				return nil, withMethod(err, "GenerateContent")
			}
			support.ConfidenceScores = make([]float64, 0, len(scores))
			for valueIndex, scoreRaw := range scores {
				score, err := rawFloat64(scoreRaw, fmt.Sprintf("%s[2][%d]", supportPath, valueIndex), evidence)
				if err != nil {
					return nil, withMethod(err, "GenerateContent")
				}
				support.ConfidenceScores = append(support.ConfidenceScores, score)
			}
		}
		supports = append(supports, support)
	}
	return supports, nil
}

func decodeGroundingSegment(raw json.RawMessage, path string, evidence json.RawMessage) (GroundingSegment, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return GroundingSegment{}, withMethod(err, "GenerateContent")
	}
	segment := GroundingSegment{}
	integerFields := []*int{&segment.PartIndex, &segment.StartIndex, &segment.EndIndex}
	for index, destination := range integerFields {
		if isJSONNull(rawAt(values, index)) {
			continue
		}
		value, err := rawInt64(values[index], fmt.Sprintf("%s[%d]", path, index), evidence)
		if err != nil {
			return GroundingSegment{}, withMethod(err, "GenerateContent")
		}
		*destination = int(value)
	}
	if textRaw := rawAt(values, 3); !isJSONNull(textRaw) {
		segment.Text, err = rawString(textRaw, path+"[3]", evidence)
		if err != nil {
			return GroundingSegment{}, withMethod(err, "GenerateContent")
		}
	}
	return segment, nil
}

func validateFunctionCall(call *FunctionCall) error {
	if call.Name == "" {
		return fmt.Errorf("function call 缺少名称")
	}
	return nil
}

func decodeFunctionCall(raw json.RawMessage, path string, evidence json.RawMessage) (FunctionCall, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return FunctionCall{}, withMethod(err, "GenerateContent")
	}
	if len(values) == 0 {
		return FunctionCall{}, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: "function call 缺少名称", Raw: raw}
	}
	name, err := rawString(values[0], path+"[0]", raw)
	if err != nil {
		return FunctionCall{}, withMethod(err, "GenerateContent")
	}
	arguments := json.RawMessage(`{}`)
	if argumentsRaw := rawAt(values, 1); !isJSONNull(argumentsRaw) {
		arguments, err = decodeWireStruct(argumentsRaw, path+"[1]", evidence)
		if err != nil {
			return FunctionCall{}, err
		}
	}
	id := ""
	if idRaw := rawAt(values, 2); !isJSONNull(idRaw) {
		id, err = rawString(idRaw, path+"[2]", raw)
		if err != nil {
			return FunctionCall{}, withMethod(err, "GenerateContent")
		}
	}
	call := FunctionCall{ID: id, Name: name, Arguments: arguments}
	if err := validateFunctionCall(&call); err != nil {
		return FunctionCall{}, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: err.Error(), Raw: raw}
	}
	return call, nil
}

func decodeWireStruct(raw json.RawMessage, path string, evidence json.RawMessage) (json.RawMessage, error) {
	object, err := decodeWireStructObject(raw, path, evidence)
	if err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(object)
	return encoded, nil
}

func decodeWireStructObject(raw json.RawMessage, path string, evidence json.RawMessage) (map[string]any, error) {
	fields, err := rawArray(raw, path, evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	object := make(map[string]any)
	entriesRaw := rawAt(fields, 0)
	if isJSONNull(entriesRaw) {
		return object, nil
	}
	entries, err := rawArray(entriesRaw, path+"[0]", evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	for index, entryRaw := range entries {
		entryPath := fmt.Sprintf("%s[0][%d]", path, index)
		entry, err := rawArray(entryRaw, entryPath, evidence)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
		if len(entry) != 2 {
			return nil, &ProtocolEvidenceError{Method: "GenerateContent", Path: entryPath, Detail: "Struct map entry 字段数量错误", Raw: evidence}
		}
		key, err := rawString(entry[0], entryPath+"[0]", evidence)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
		value, err := decodeWireValue(entry[1], entryPath+"[1]", evidence)
		if err != nil {
			return nil, err
		}
		object[key] = value
	}
	return object, nil
}

func decodeWireValue(raw json.RawMessage, path string, evidence json.RawMessage) (any, error) {
	fields, err := rawArray(raw, path, evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	variant := -1
	for index := 0; index < 6; index++ {
		if !isJSONNull(rawAt(fields, index)) {
			if variant >= 0 {
				return nil, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: "Value 同时设置多个 oneof 字段", Raw: evidence}
			}
			variant = index
		}
	}
	switch variant {
	case 0:
		code, err := rawInt64(fields[0], path+"[0]", evidence)
		if err != nil || code != 0 {
			return nil, &ProtocolEvidenceError{Method: "GenerateContent", Path: path + "[0]", Detail: "null Value 枚举无效", Raw: evidence}
		}
		return nil, nil
	case 1:
		var number float64
		if err := json.Unmarshal(fields[1], &number); err != nil {
			return nil, &ProtocolEvidenceError{Method: "GenerateContent", Path: path + "[1]", Detail: "number Value 无效", Raw: evidence}
		}
		return number, nil
	case 2:
		value, err := rawString(fields[2], path+"[2]", evidence)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
		return value, nil
	case 3:
		value, err := rawBool(fields[3], path+"[3]", evidence)
		if err != nil {
			return nil, withMethod(err, "GenerateContent")
		}
		return value, nil
	case 4:
		return decodeWireStructObject(fields[4], path+"[4]", evidence)
	case 5:
		return decodeWireList(fields[5], path+"[5]", evidence)
	default:
		return nil, &ProtocolEvidenceError{Method: "GenerateContent", Path: path, Detail: "Value 缺少 oneof 字段", Raw: evidence}
	}
}

func decodeWireList(raw json.RawMessage, path string, evidence json.RawMessage) ([]any, error) {
	fields, err := rawArray(raw, path, evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	itemsRaw := rawAt(fields, 0)
	if isJSONNull(itemsRaw) {
		return []any{}, nil
	}
	items, err := rawArray(itemsRaw, path+"[0]", evidence)
	if err != nil {
		return nil, withMethod(err, "GenerateContent")
	}
	values := make([]any, 0, len(items))
	for index, item := range items {
		value, err := decodeWireValue(item, fmt.Sprintf("%s[0][%d]", path, index), evidence)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

func decodeTranscriptMetadata(raw json.RawMessage, path string, evidence json.RawMessage) (TranscriptMetadata, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return TranscriptMetadata{}, withMethod(err, "GenerateContent")
	}
	metadata := TranscriptMetadata{}
	if textRaw := rawAt(values, 0); !isJSONNull(textRaw) {
		metadata.Text, err = rawString(textRaw, path+"[0]", evidence)
		if err != nil {
			return TranscriptMetadata{}, withMethod(err, "GenerateContent")
		}
	}
	if speakerRaw := rawAt(values, 1); !isJSONNull(speakerRaw) {
		metadata.Speaker, err = rawString(speakerRaw, path+"[1]", evidence)
		if err != nil {
			return TranscriptMetadata{}, withMethod(err, "GenerateContent")
		}
	}
	wordsRaw := rawAt(values, 2)
	if isJSONNull(wordsRaw) {
		return metadata, nil
	}
	words, err := rawArray(wordsRaw, path+"[2]", evidence)
	if err != nil {
		return TranscriptMetadata{}, withMethod(err, "GenerateContent")
	}
	metadata.Words = make([]TranscriptWord, 0, len(words))
	for index, wordRaw := range words {
		word, err := decodeTranscriptWord(wordRaw, fmt.Sprintf("%s[2][%d]", path, index), evidence)
		if err != nil {
			return TranscriptMetadata{}, err
		}
		metadata.Words = append(metadata.Words, word)
	}
	return metadata, nil
}

// decodeTranscriptWord 解码 AudioTranscription.WordInfo：word、start_offset、end_offset
func decodeTranscriptWord(raw json.RawMessage, path string, evidence json.RawMessage) (TranscriptWord, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return TranscriptWord{}, withMethod(err, "GenerateContent")
	}
	word := TranscriptWord{}
	if textRaw := rawAt(values, 0); !isJSONNull(textRaw) {
		if word.Word, err = rawString(textRaw, path+"[0]", evidence); err != nil {
			return TranscriptWord{}, withMethod(err, "GenerateContent")
		}
	}
	if startRaw := rawAt(values, 1); !isJSONNull(startRaw) {
		word.Start, err = decodeTranscriptDuration(startRaw, path+"[1]", evidence)
		if err != nil {
			return TranscriptWord{}, err
		}
	}
	if endRaw := rawAt(values, 2); !isJSONNull(endRaw) {
		word.End, err = decodeTranscriptDuration(endRaw, path+"[2]", evidence)
		if err != nil {
			return TranscriptWord{}, err
		}
	}
	return word, nil
}

func decodeTranscriptDuration(raw json.RawMessage, path string, evidence json.RawMessage) (TranscriptDuration, error) {
	values, err := rawArray(raw, path, evidence)
	if err != nil {
		return TranscriptDuration{}, withMethod(err, "GenerateContent")
	}
	duration := TranscriptDuration{}
	if secondsRaw := rawAt(values, 0); !isJSONNull(secondsRaw) {
		duration.Seconds, err = rawInt64(secondsRaw, path+"[0]", evidence)
		if err != nil {
			return TranscriptDuration{}, withMethod(err, "GenerateContent")
		}
	}
	if nanosRaw := rawAt(values, 1); !isJSONNull(nanosRaw) {
		duration.Nanos, err = rawInt64(nanosRaw, path+"[1]", evidence)
		if err != nil {
			return TranscriptDuration{}, withMethod(err, "GenerateContent")
		}
	}
	return duration, nil
}

// Blob 表示内联二进制内容
type Blob struct {
	MIME string `json:"mime"`
	Data []byte `json:"data"`
}

// ExternalMedia 表示可由 AI Studio 直接读取的外部媒体
type ExternalMedia struct {
	MIME string `json:"mime"`
	URL  string `json:"url"`
}

// FileRef 表示已上传文件引用
type FileRef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	MIME string `json:"mime,omitempty"`
}

// UploadRef 表示经 AI Studio /_/upload 上传的附件引用
type UploadRef struct {
	MIME string `json:"mime"`
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// VideoMetadata 是视频 Part 的截取起止与采样帧率，起止为 Duration 字符串
type VideoMetadata struct {
	StartOffset string   `json:"start_offset,omitempty"`
	EndOffset   string   `json:"end_offset,omitempty"`
	FPS         *float64 `json:"fps,omitempty"`
}

// ServerToolStep 是上游服务端工具的一次调用或其结果，Type 为 Gemini API ToolType 枚举名，Data 为调用参数或结果
type ServerToolStep struct {
	ID   string          `json:"id,omitempty"`
	Type string          `json:"type"`
	Name string          `json:"name,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// FunctionCall 表示模型发起的函数调用
type FunctionCall struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Arguments        json.RawMessage `json:"arguments"`
	ThoughtSignature string          `json:"thought_signature,omitempty"`
}

// FunctionResult 表示客户端返回的函数结果
type FunctionResult struct {
	ID      string          `json:"id"`
	Name    string          `json:"name,omitempty"`
	Content json.RawMessage `json:"content"`
	// WillContinue 表示非阻塞函数之后还会发送同一调用的响应
	WillContinue bool `json:"will_continue,omitempty"`
}

// ExecutableCode 表示 AI Studio 内置代码执行器生成的代码
type ExecutableCode struct {
	Language string `json:"language"`
	Code     string `json:"code"`
	ID       string `json:"id,omitempty"`
}

// CodeExecutionResult 表示 AI Studio 内置代码执行器返回的结果
type CodeExecutionResult struct {
	Outcome string `json:"outcome"`
	Output  string `json:"output,omitempty"`
	ID      string `json:"id,omitempty"`
}

// SearchEntryPoint 表示 Google Search 返回的搜索入口
type SearchEntryPoint struct {
	RenderedContent string `json:"rendered_content,omitempty"`
	SDKBlob         string `json:"sdk_blob,omitempty"`
}

// GroundingChunk 表示 Google 工具检索到的一个来源，Source 为 web、image、retrieved_context 或 maps
type GroundingChunk struct {
	Source  string `json:"source"`
	URI     string `json:"uri,omitempty"`
	Title   string `json:"title,omitempty"`
	Text    string `json:"text,omitempty"`
	PlaceID string `json:"place_id,omitempty"`
	// ImageURI 是图片搜索来源的图片地址，URI 为图片所在网页
	ImageURI string `json:"image_uri,omitempty"`
	Domain   string `json:"domain,omitempty"`
	// PlaceAnswerSources 是 Maps 来源的评论片段
	PlaceAnswerSources json.RawMessage `json:"place_answer_sources,omitempty"`
	// SiteName 与 SearchResultMapping 是网页来源的站点名与它在搜索结果中的位置
	SiteName            string          `json:"site_name,omitempty"`
	SearchResultMapping json.RawMessage `json:"search_result_mapping,omitempty"`
	// Origin 与 ReferenceID 是上游给出的来源产生方式与引用编号
	Origin      string `json:"origin,omitempty"`
	ReferenceID string `json:"reference_id,omitempty"`
}

// GroundingSegment 表示正文中由来源支撑的片段
type GroundingSegment struct {
	PartIndex  int    `json:"part_index,omitempty"`
	StartIndex int    `json:"start_index,omitempty"`
	EndIndex   int    `json:"end_index,omitempty"`
	Text       string `json:"text,omitempty"`
}

// GroundingSupport 表示正文片段与来源下标的关联
type GroundingSupport struct {
	Segment          GroundingSegment `json:"segment"`
	ChunkIndices     []int            `json:"chunk_indices,omitempty"`
	ConfidenceScores []float64        `json:"confidence_scores,omitempty"`
	// RenderedParts 是该片段对应的图片等渲染 Part 下标
	RenderedParts []int `json:"rendered_parts,omitempty"`
	// Origin 是上游给出的支撑关系产生方式
	Origin string `json:"origin,omitempty"`
}

// GroundingMetadata 表示 Google Search、URL Context 和 Maps 的来源信息
type GroundingMetadata struct {
	SearchEntryPoint       *SearchEntryPoint  `json:"search_entry_point,omitempty"`
	Chunks                 []GroundingChunk   `json:"chunks,omitempty"`
	Supports               []GroundingSupport `json:"supports,omitempty"`
	DynamicRetrievalScore  *float64           `json:"dynamic_retrieval_score,omitempty"`
	WebSearchQueries       []string           `json:"web_search_queries,omitempty"`
	ImageSearchQueries     []string           `json:"image_search_queries,omitempty"`
	MapsWidgetContextToken string             `json:"maps_widget_context_token,omitempty"`
	URLContext             []URLMetadata      `json:"url_context,omitempty"`
}

// URLMetadata 表示 URL context 工具读取的一个网址与读取结果
type URLMetadata struct {
	RetrievedURL string `json:"retrieved_url"`
	Status       string `json:"status"`
}

// Part 表示规范消息中的一个内容块
type Part struct {
	Text                string               `json:"text,omitempty"`
	InlineData          *Blob                `json:"inline_data,omitempty"`
	ExternalMedia       *ExternalMedia       `json:"external_media,omitempty"`
	File                *FileRef             `json:"file,omitempty"`
	Upload              *UploadRef           `json:"upload,omitempty"`
	FunctionCall        *FunctionCall        `json:"function_call,omitempty"`
	FunctionResult      *FunctionResult      `json:"function_result,omitempty"`
	ExecutableCode      *ExecutableCode      `json:"executable_code,omitempty"`
	CodeExecutionResult *CodeExecutionResult `json:"code_execution_result,omitempty"`
	Thought             bool                 `json:"thought,omitempty"`
	ThoughtSignature    string               `json:"thought_signature,omitempty"`
	SpeechMetadata      *SpeechMetadata      `json:"speech_metadata,omitempty"`
	VideoMetadata       *VideoMetadata       `json:"video_metadata,omitempty"`
	// MediaProcessing 为视频处理方式 STATIC 或 AGENTIC
	MediaProcessing string          `json:"media_processing,omitempty"`
	ToolCall        *ServerToolStep `json:"tool_call,omitempty"`
	ToolResponse    *ServerToolStep `json:"tool_response,omitempty"`
	// Transcript 是转录正文附带的说话人和逐词时间
	Transcript *TranscriptMetadata `json:"transcript,omitempty"`
	// DisplayName 是媒体给模型引用的名称
	DisplayName string `json:"display_name,omitempty"`
	// MediaResolution 是该媒体的输入分辨率，取 Gemini API 枚举名
	MediaResolution string `json:"media_resolution,omitempty"`
}

// SpeechMetadata 表示语音文本分段的说话人与风格
type SpeechMetadata struct {
	Speaker string `json:"speaker,omitempty"`
	Style   string `json:"style,omitempty"`
}

// Usage 表示一次生成的 token 用量，CachedTokens 是 InputTokens 中命中上游缓存的部分
type Usage struct {
	InputTokens         int64 `json:"input_tokens"`
	CachedTokens        int64 `json:"cached_tokens,omitempty"`
	OutputTokens        int64 `json:"output_tokens"`
	ReasoningTokens     int64 `json:"reasoning_tokens,omitempty"`
	ToolTokens          int64 `json:"tool_tokens,omitempty"`
	TotalTokens         int64 `json:"total_tokens"`
	OutputTokensMissing bool  `json:"-"`
	// Details 是上游按模态细分的用量与服务等级
	Details *UsageDetails `json:"-"`
}

// ModalityTokenCount 是单一模态的 token 数
type ModalityTokenCount struct {
	Modality   string `json:"modality"`
	TokenCount int64  `json:"tokenCount,omitempty"`
}

// UsageDetails 是 Gemini API usageMetadata 的模态细分与服务等级
type UsageDetails struct {
	PromptTokensDetails        []ModalityTokenCount `json:"promptTokensDetails,omitempty"`
	CacheTokensDetails         []ModalityTokenCount `json:"cacheTokensDetails,omitempty"`
	CandidatesTokensDetails    []ModalityTokenCount `json:"candidatesTokensDetails,omitempty"`
	ToolUsePromptTokensDetails []ModalityTokenCount `json:"toolUsePromptTokensDetails,omitempty"`
	ServiceTier                string               `json:"serviceTier,omitempty"`
	// BilledToolCalls、ToolCallStats、ModelInvocationTokenCounts、RawPromptTokenCount 与 NonGroundingModelInvocationTokenCounts 是 Gemini API 输出但不在公开定义中的用量字段
	BilledToolCalls                        json.RawMessage `json:"billedToolCalls,omitempty"`
	ToolCallStats                          json.RawMessage `json:"toolCallStats,omitempty"`
	ModelInvocationTokenCounts             json.RawMessage `json:"modelInvocationTokenCounts,omitempty"`
	RawPromptTokenCount                    int64           `json:"rawPromptTokenCount,omitempty"`
	NonGroundingModelInvocationTokenCounts json.RawMessage `json:"nonGroundingModelInvocationTokenCounts,omitempty"`
}

// present 表示上游给出了任一细分或服务等级
func (details UsageDetails) present() bool {
	return len(details.PromptTokensDetails)+len(details.CacheTokensDetails)+len(details.CandidatesTokensDetails)+len(details.ToolUsePromptTokensDetails)+len(details.BilledToolCalls)+len(details.ToolCallStats)+len(details.ModelInvocationTokenCounts)+len(details.NonGroundingModelInvocationTokenCounts) > 0 || details.ServiceTier != "" || details.RawPromptTokenCount != 0
}

// Citation 表示模型返回的来源
type Citation struct {
	URL     string `json:"url"`
	Title   string `json:"title,omitempty"`
	Start   int    `json:"start,omitempty"`
	End     int    `json:"end,omitempty"`
	License string `json:"license,omitempty"`
}

// TranscriptDuration 表示转录时间值
type TranscriptDuration struct {
	Seconds int64 `json:"seconds"`
	Nanos   int64 `json:"nanos,omitempty"`
}

// TranscriptWord 是转录中的一个词与起止时间
type TranscriptWord struct {
	Word  string             `json:"word"`
	Start TranscriptDuration `json:"start"`
	End   TranscriptDuration `json:"end"`
}

// TranscriptMetadata 表示转录正文附带的说话人和逐词时间
type TranscriptMetadata struct {
	Text    string           `json:"text"`
	Speaker string           `json:"speaker,omitempty"`
	Words   []TranscriptWord `json:"words,omitempty"`
}

// EventKind 表示规范流事件类型
type EventKind string

const (
	// EventText 表示正文增量
	EventText EventKind = "text"
	// EventReasoning 表示思考摘要增量
	EventReasoning EventKind = "reasoning"
	// EventToolCall 表示函数调用
	EventToolCall EventKind = "tool_call"
	// EventServerToolCall 表示上游服务端工具调用
	EventServerToolCall EventKind = "server_tool_call"
	// EventServerToolResponse 表示上游服务端工具结果
	EventServerToolResponse EventKind = "server_tool_response"
	// EventExecutableCode 表示内置代码执行器生成代码
	EventExecutableCode EventKind = "executable_code"
	// EventCodeExecutionResult 表示内置代码执行结果
	EventCodeExecutionResult EventKind = "code_execution_result"
	// EventGrounding 表示 Google 工具来源信息
	EventGrounding EventKind = "grounding"
	// EventCitation 表示来源信息
	EventCitation EventKind = "citation"
	// EventMedia 表示媒体产物
	EventMedia EventKind = "media"
	// EventThoughtSignature 表示独立思考签名
	EventThoughtSignature EventKind = "thought_signature"
	// EventUsage 表示权威用量
	EventUsage EventKind = "usage"
	// EventFinish 表示正常完成
	EventFinish EventKind = "finish"
	// EventError 表示上游错误
	EventError EventKind = "error"
)

// Event 表示协议核心输出的规范事件，内容事件携带上游返回的完整 Part
type Event struct {
	Kind EventKind `json:"kind"`
	Part
	Grounding    *GroundingMetadata `json:"grounding,omitempty"`
	Citation     *Citation          `json:"citation,omitempty"`
	Usage        *Usage             `json:"usage,omitempty"`
	FinishReason string             `json:"finish_reason,omitempty"`
	// EnvironmentID 是 agent 交互结束时返回的远程环境 ID
	EnvironmentID string `json:"environment_id,omitempty"`
	FinishMessage string `json:"finish_message,omitempty"`
	StopSequence  string `json:"stop_sequence,omitempty"`
	ProviderModel string `json:"provider_model,omitempty"`
	// SafetyRatings 是结束事件携带的候选安全评级
	SafetyRatings []SafetyRating `json:"safety_ratings,omitempty"`
	// TurnToken 是上游响应帧的轮次令牌
	TurnToken string `json:"turn_token,omitempty"`
	// DebugInfo 是 Build 通道单次响应的 debugInfo
	DebugInfo json.RawMessage `json:"debug_info,omitempty"`
	// DetailedFinishReason 是 Build 通道结束事件的 detailedFinishReason
	DetailedFinishReason json.RawMessage `json:"detailed_finish_reason,omitempty"`
	// ResponseID 是上游给出的该响应的 responseId
	ResponseID string `json:"response_id,omitempty"`
	// InteractionID 与 AccountID 是 agent 后台任务的上游 interaction ID 与所属账户，随结束事件给出
	InteractionID string `json:"interaction_id,omitempty"`
	AccountID     string `json:"account_id,omitempty"`
	// FrameUsage 是事件所在上游帧给出的累计用量
	FrameUsage *Usage `json:"frame_usage,omitempty"`
	// FinishFrame 表示事件来自带结束原因的上游帧
	FinishFrame bool  `json:"finish_frame,omitempty"`
	Err         error `json:"-"`
	// TrailingError 是上游在函数调用之后结束生成的错误，结束事件仍按正常完成输出给客户端
	TrailingError error `json:"-"`
}

// SafetyRating 是候选或输入在一个安全类别上的评级，取值为 Gemini API 枚举名
type SafetyRating struct {
	Category    string `json:"category"`
	Probability string `json:"probability"`
	Blocked     bool   `json:"blocked,omitempty"`
}

// ErrRegionNotSupported 表示 AI Studio 不支持当前出口地区
var ErrRegionNotSupported = errors.New("AI Studio 不支持当前出口地区，为该账户或全局代理换用支持地区的出口")

// ErrAgeRequirement 表示账户未满足 AI Studio 的年龄要求
var ErrAgeRequirement = errors.New("账户未满足 AI Studio 的年龄要求（年满 18 岁），在 Google 账户中核对生日或完成年龄验证")

// ErrWorkspaceDisabled 表示账户所属的 Google Workspace 没有开放 AI Studio
var ErrWorkspaceDisabled = errors.New("账户所属的 Google Workspace 没有开放 AI Studio，联系组织管理员开启")

// ErrAccountVerification 表示 Google 要求先验证账户才能继续使用 Gemini API
var ErrAccountVerification = errors.New("Google 要求先验证该账户才能继续使用 Gemini API，在官网完成账户验证")

const (
	// AvailableRegionsURL 是官网在出口地区不受支持时跳转的页面
	AvailableRegionsURL = "https://aistudio.google.com/docs/available-regions"
	// AgeRequirementsURL 是官网在账户未满足年龄要求时跳转的页面
	AgeRequirementsURL = "https://aistudio.google.com/docs/troubleshoot-ai-studio#age-requirements"
	// WorkspaceURL 是官网在 Workspace 没有开放 AI Studio 时跳转的页面
	WorkspaceURL = "https://aistudio.google.com/docs/workspace"
	// AccountVerificationURL 是上游要求验证账户时给出的验证页面
	AccountVerificationURL = "https://aistudio.google.com/verify-account"
)

// AccessDenial 是官网拒绝出口或账户使用 AI Studio 的原因与跳转页
type AccessDenial struct {
	Err error
	URL string
}

func (denial *AccessDenial) Error() string {
	return fmt.Sprintf("%v，官网跳转 %s", denial.Err, denial.URL)
}

func (denial *AccessDenial) Unwrap() error {
	return denial.Err
}

// DenialForMessage 返回官网对 GetLoggingContext 403 消息跳转的原因与页面，以及生成请求 403 消息要求验证账户时的验证页面，其他消息返回 nil
func DenialForMessage(message string) *AccessDenial {
	if strings.HasPrefix(message, "Your account must be verified before it can continue using the Gemini API.") {
		return &AccessDenial{Err: ErrAccountVerification, URL: AccountVerificationURL}
	}
	switch message {
	case "Early Access Apps disabled.", "Core data access for Early Access Apps disabled.", "AI Studio app is disabled.":
		return &AccessDenial{Err: ErrWorkspaceDisabled, URL: WorkspaceURL}
	case "Region not supported.":
		return &AccessDenial{Err: ErrRegionNotSupported, URL: AvailableRegionsURL}
	case "Account not supported.":
		return &AccessDenial{Err: ErrAgeRequirement, URL: AgeRequirementsURL}
	}
	return nil
}
