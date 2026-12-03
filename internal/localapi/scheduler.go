package localapi

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	DefaultMaxQueueSize   = 4
	MaxAllowedQueueSize   = 32
	DefaultQueueTimeout   = 60 * time.Second
	MinQueueTimeout       = 1 * time.Second
	MaxQueueTimeout       = 5 * time.Minute
)

var (
	ErrQueueFull        = errors.New("request queue is full")
	ErrQueueTimeout     = errors.New("request timed out waiting in queue")
	ErrQueueCancelled   = errors.New("queued request cancelled")
	ErrServiceStopping  = errors.New("service is stopping")
	ErrAccountSwitched  = errors.New("active account changed while queued")
)

type SchedulerConfig struct {
	MaxQueueSize int           `json:"max_queue_size"`
	QueueTimeout time.Duration `json:"queue_timeout"`
}

func DefaultSchedulerConfig() SchedulerConfig {
	return SchedulerConfig{
		MaxQueueSize: DefaultMaxQueueSize,
		QueueTimeout: DefaultQueueTimeout,
	}
}

func normalizeSchedulerConfig(cfg SchedulerConfig) SchedulerConfig {
	if cfg.MaxQueueSize < 0 {
		cfg.MaxQueueSize = 0
	}
	if cfg.MaxQueueSize > MaxAllowedQueueSize {
		cfg.MaxQueueSize = MaxAllowedQueueSize
	}
	if cfg.QueueTimeout <= 0 {
		cfg.QueueTimeout = DefaultQueueTimeout
	}
	if cfg.QueueTimeout < MinQueueTimeout {
		cfg.QueueTimeout = MinQueueTimeout
	}
	if cfg.QueueTimeout > MaxQueueTimeout {
		cfg.QueueTimeout = MaxQueueTimeout
	}
	return cfg
}

// QueueSnapshot is a safe, metadata-only view of the request scheduler.
type QueueSnapshot struct {
	Running              int    `json:"running"`
	Queued               int    `json:"queued"`
	MaxQueueSize         int    `json:"max_queue_size"`
	QueueTimeoutMs       int64  `json:"queue_timeout_ms"`
	CurrentRequestID     string `json:"current_request_id,omitempty"`
	CurrentAccountID     string `json:"current_account_id,omitempty"`
	CurrentModelID       string `json:"current_model_id,omitempty"`
	CurrentRunDurationMs int64  `json:"current_run_duration_ms"`
	OldestWaitDurationMs int64  `json:"oldest_wait_duration_ms"`
	Completed            uint64 `json:"completed"`
	Cancelled            uint64 `json:"cancelled"`
	TimedOut             uint64 `json:"timed_out"`
	RejectedFull         uint64 `json:"rejected_full"`
}

type queuedRequest struct {
	id         string
	accountID  string
	modelID    string
	enqueuedAt time.Time
	grant      chan error
	done       bool
}

type activeExecution struct {
	id         string
	accountID  string
	modelID    string
	enqueuedAt time.Time
	startedAt  time.Time
	cancel     context.CancelFunc
}

type Lease struct {
	RequestID  string
	AccountID  string
	ModelID    string
	EnqueuedAt time.Time
	StartedAt  time.Time
	QueueWait  time.Duration
	Ctx        context.Context
	cancel     context.CancelFunc
	scheduler  *requestScheduler
	releaseOnce sync.Once
}

func (l *Lease) Release(status string) {
	if l == nil || l.scheduler == nil {
		return
	}
	l.releaseOnce.Do(func() {
		if l.cancel != nil {
			l.cancel()
		}
		l.scheduler.release(l.RequestID, status)
	})
}

// requestScheduler enforces strict single-slot upstream concurrency with a
// bounded FIFO wait queue, per-request timeout, active/queued cancellation,
// account ownership checks, and clean shutdown draining.
type requestScheduler struct {
	mu           sync.Mutex
	cfg          SchedulerConfig
	closed       bool
	active       *activeExecution
	queue        []*queuedRequest
	idleCh       chan struct{}
	completed    uint64
	cancelled    uint64
	timedOut     uint64
	rejectedFull uint64
	onChange     func(QueueSnapshot)
}

func newRequestScheduler(cfg SchedulerConfig, onChange func(QueueSnapshot)) *requestScheduler {
	idle := make(chan struct{})
	close(idle)
	return &requestScheduler{
		cfg:      normalizeSchedulerConfig(cfg),
		idleCh:   idle,
		onChange: onChange,
	}
}

func (rs *requestScheduler) Config() SchedulerConfig {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.cfg
}

func (rs *requestScheduler) UpdateConfig(cfg SchedulerConfig) SchedulerConfig {
	normalized := normalizeSchedulerConfig(cfg)
	rs.mu.Lock()
	rs.cfg = normalized
	snap := rs.snapshotLocked(time.Now())
	rs.mu.Unlock()
	rs.notify(snap)
	return normalized
}

func (rs *requestScheduler) Snapshot() QueueSnapshot {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.snapshotLocked(time.Now())
}

func (rs *requestScheduler) snapshotLocked(now time.Time) QueueSnapshot {
	snap := QueueSnapshot{
		Queued:         len(rs.queue),
		MaxQueueSize:   rs.cfg.MaxQueueSize,
		QueueTimeoutMs: rs.cfg.QueueTimeout.Milliseconds(),
		Completed:      rs.completed,
		Cancelled:      rs.cancelled,
		TimedOut:       rs.timedOut,
		RejectedFull:   rs.rejectedFull,
	}
	if rs.active != nil {
		snap.Running = 1
		snap.CurrentRequestID = rs.active.id
		snap.CurrentAccountID = rs.active.accountID
		snap.CurrentModelID = rs.active.modelID
		if dur := now.Sub(rs.active.startedAt); dur > 0 {
			snap.CurrentRunDurationMs = dur.Milliseconds()
		}
	}
	if len(rs.queue) > 0 {
		if dur := now.Sub(rs.queue[0].enqueuedAt); dur > 0 {
			snap.OldestWaitDurationMs = dur.Milliseconds()
		}
	}
	return snap
}

func (rs *requestScheduler) notify(snap QueueSnapshot) {
	if rs.onChange != nil {
		rs.onChange(snap)
	}
}

func (rs *requestScheduler) BusyForAccount(accountID string) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.active != nil && (accountID == "" || rs.active.accountID == accountID) {
		return true
	}
	for _, item := range rs.queue {
		if accountID == "" || item.accountID == accountID {
			return true
		}
	}
	return false
}

// Acquire enters the single execution slot immediately if idle, or waits in
// FIFO order up to QueueTimeout. Client cancellation removes the waiter from
// the queue immediately without blocking other requests.
func (rs *requestScheduler) Acquire(
	parent context.Context,
	requestID, accountID, modelID string,
) (*Lease, time.Duration, error) {
	now := time.Now()
	rs.mu.Lock()
	if rs.closed {
		rs.mu.Unlock()
		return nil, 0, ErrServiceStopping
	}
	if rs.active == nil {
		lease := rs.startActiveLocked(parent, requestID, accountID, modelID, now, now)
		snap := rs.snapshotLocked(now)
		rs.mu.Unlock()
		rs.notify(snap)
		return lease, 0, nil
	}
	if len(rs.queue) >= rs.cfg.MaxQueueSize {
		rs.rejectedFull++
		snap := rs.snapshotLocked(now)
		rs.mu.Unlock()
		rs.notify(snap)
		return nil, 0, ErrQueueFull
	}
	timeout := rs.cfg.QueueTimeout
	entry := &queuedRequest{
		id:         requestID,
		accountID:  accountID,
		modelID:    modelID,
		enqueuedAt: now,
		grant:      make(chan error, 1),
	}
	rs.queue = append(rs.queue, entry)
	snap := rs.snapshotLocked(now)
	rs.mu.Unlock()
	rs.notify(snap)

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err := <-entry.grant:
		wait := time.Since(now)
		if err != nil {
			return nil, wait, err
		}
		// Slot was already assigned to this request by dispatchNextLocked.
		rs.mu.Lock()
		if rs.closed || parent.Err() != nil {
			// Release slot immediately if parent cancelled concurrently with grant.
			isClosed := rs.closed
			rs.mu.Unlock()
			rs.release(requestID, "cancelled")
			if isClosed {
				return nil, wait, ErrServiceStopping
			}
			return nil, wait, parent.Err()
		}
		execCtx, cancel := context.WithCancel(parent)
		if rs.active != nil && rs.active.id == requestID {
			rs.active.cancel = cancel
		}
		startedAt := now.Add(wait)
		if rs.active != nil && rs.active.id == requestID {
			startedAt = rs.active.startedAt
		}
		lease := &Lease{
			RequestID:  requestID,
			AccountID:  accountID,
			ModelID:    modelID,
			EnqueuedAt: now,
			StartedAt:  startedAt,
			QueueWait:  startedAt.Sub(now),
			Ctx:        execCtx,
			cancel:     cancel,
			scheduler:  rs,
		}
		rs.mu.Unlock()
		return lease, lease.QueueWait, nil

	case <-parent.Done():
		wait := time.Since(now)
		if rs.removeQueued(entry, "cancelled") {
			return nil, wait, parent.Err()
		}
		// Entry was granted just before cancellation. Drain grant and release if acquired.
		if err := <-entry.grant; err == nil {
			rs.release(requestID, "cancelled")
		}
		return nil, wait, parent.Err()

	case <-timer.C:
		wait := time.Since(now)
		if rs.removeQueued(entry, "timeout") {
			return nil, wait, ErrQueueTimeout
		}
		// Entry was granted right as timer expired.
		if err := <-entry.grant; err == nil {
			if parent.Err() != nil {
				rs.release(requestID, "cancelled")
				return nil, wait, parent.Err()
			}
			rs.mu.Lock()
			execCtx, cancel := context.WithCancel(parent)
			if rs.active != nil && rs.active.id == requestID {
				rs.active.cancel = cancel
			}
			startedAt := now.Add(wait)
			if rs.active != nil && rs.active.id == requestID {
				startedAt = rs.active.startedAt
			}
			lease := &Lease{
				RequestID:  requestID,
				AccountID:  accountID,
				ModelID:    modelID,
				EnqueuedAt: now,
				StartedAt:  startedAt,
				QueueWait:  startedAt.Sub(now),
				Ctx:        execCtx,
				cancel:     cancel,
				scheduler:  rs,
			}
			rs.mu.Unlock()
			return lease, lease.QueueWait, nil
		}
		return nil, wait, ErrQueueTimeout
	}
}

func (rs *requestScheduler) startActiveLocked(
	parent context.Context,
	requestID, accountID, modelID string,
	enqueuedAt, startedAt time.Time,
) *Lease {
	execCtx, cancel := context.WithCancel(parent)
	rs.active = &activeExecution{
		id:         requestID,
		accountID:  accountID,
		modelID:    modelID,
		enqueuedAt: enqueuedAt,
		startedAt:  startedAt,
		cancel:     cancel,
	}
	rs.idleCh = make(chan struct{})
	return &Lease{
		RequestID:  requestID,
		AccountID:  accountID,
		ModelID:    modelID,
		EnqueuedAt: enqueuedAt,
		StartedAt:  startedAt,
		QueueWait:  startedAt.Sub(enqueuedAt),
		Ctx:        execCtx,
		cancel:     cancel,
		scheduler:  rs,
	}
}

func (rs *requestScheduler) removeQueued(target *queuedRequest, reason string) bool {
	rs.mu.Lock()
	defer func() {
		snap := rs.snapshotLocked(time.Now())
		rs.mu.Unlock()
		rs.notify(snap)
	}()
	if target.done {
		return false
	}
	for i, item := range rs.queue {
		if item == target {
			rs.queue = append(rs.queue[:i], rs.queue[i+1:]...)
			target.done = true
			switch reason {
			case "timeout":
				rs.timedOut++
			default:
				rs.cancelled++
			}
			return true
		}
	}
	return false
}

func (rs *requestScheduler) release(requestID, status string) {
	now := time.Now()
	rs.mu.Lock()
	if rs.active == nil || rs.active.id != requestID {
		rs.mu.Unlock()
		return
	}
	switch status {
	case "cancelled":
		rs.cancelled++
	default:
		rs.completed++
	}
	rs.active = nil
	if !rs.closed && len(rs.queue) > 0 {
		next := rs.queue[0]
		rs.queue = rs.queue[1:]
		next.done = true
		rs.active = &activeExecution{
			id:         next.id,
			accountID:  next.accountID,
			modelID:    next.modelID,
			enqueuedAt: next.enqueuedAt,
			startedAt:  now,
		}
		next.grant <- nil
	} else {
		close(rs.idleCh)
	}
	snap := rs.snapshotLocked(now)
	rs.mu.Unlock()
	rs.notify(snap)
}

// CancelQueued cancels one queued request by ID (or all queued if id == "").
func (rs *requestScheduler) CancelQueued(requestID string) int {
	rs.mu.Lock()
	var kept []*queuedRequest
	count := 0
	for _, item := range rs.queue {
		if requestID == "" || item.id == requestID {
			item.done = true
			rs.cancelled++
			item.grant <- ErrQueueCancelled
			count++
		} else {
			kept = append(kept, item)
		}
	}
	rs.queue = kept
	snap := rs.snapshotLocked(time.Now())
	rs.mu.Unlock()
	if count > 0 {
		rs.notify(snap)
	}
	return count
}

// CancelQueuedForAccount rejects queued requests bound to accountID (or all
// non-offline queued requests when accountID == "*").
func (rs *requestScheduler) CancelQueuedForAccount(accountID string, reason error) int {
	if reason == nil {
		reason = ErrAccountSwitched
	}
	rs.mu.Lock()
	var kept []*queuedRequest
	count := 0
	for _, item := range rs.queue {
		match := (accountID == "*" && item.accountID != "") || (accountID != "" && item.accountID == accountID)
		if match {
			item.done = true
			rs.cancelled++
			item.grant <- reason
			count++
		} else {
			kept = append(kept, item)
		}
	}
	rs.queue = kept
	snap := rs.snapshotLocked(time.Now())
	rs.mu.Unlock()
	if count > 0 {
		rs.notify(snap)
	}
	return count
}

// CancelActive cancels the currently running request if any.
func (rs *requestScheduler) CancelActive() bool {
	rs.mu.Lock()
	var cancel context.CancelFunc
	if rs.active != nil {
		cancel = rs.active.cancel
	}
	rs.mu.Unlock()
	if cancel != nil {
		cancel()
		return true
	}
	return false
}

// Shutdown rejects all queued requests, cancels the active request, and waits
// until the active execution slot has completely drained.
func (rs *requestScheduler) Shutdown() {
	rs.mu.Lock()
	rs.closed = true
	for _, item := range rs.queue {
		item.done = true
		rs.cancelled++
		item.grant <- ErrServiceStopping
	}
	rs.queue = nil
	var cancel context.CancelFunc
	if rs.active != nil {
		cancel = rs.active.cancel
	}
	idle := rs.idleCh
	snap := rs.snapshotLocked(time.Now())
	rs.mu.Unlock()
	rs.notify(snap)
	if cancel != nil {
		cancel()
	}
	if idle != nil {
		<-idle
	}
}
