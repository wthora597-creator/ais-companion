// Extract a receive-side declaration closure from a pinned AIStudio2API checkout.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type declaration struct {
	file string
	node ast.Decl
}

type sourceLine struct {
	Symbol string `json:"symbol"`
	File   string `json:"file"`
	Line   int    `json:"line"`
}

func main() {
	if len(os.Args) != 3 {
		panic("usage: go run ./extract <upstream-root> <output-dir>")
	}
	source := filepath.Join(os.Args[1], "internal", "aistudio")
	files, err := filepath.Glob(filepath.Join(source, "*.go"))
	check(err)
	files = append(files, filepath.Join(os.Args[1], "internal", "camoufoxnative", "types.go"))
	set := token.NewFileSet()
	byName := make(map[string]*declaration)
	imports := make(map[string]map[string]string)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(set, name, nil, parser.ParseComments)
		check(err)
		imports[name] = make(map[string]string)
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			check(err)
			alias := filepath.Base(path)
			if spec.Name != nil {
				alias = spec.Name.Name
			}
			imports[name][alias] = path
		}
		for _, node := range file.Decls {
			item := &declaration{file: name, node: node}
			for _, symbol := range names(node) {
				if byName[symbol] != nil {
					if strings.Contains(name, "/camoufoxnative/") {
						continue
					}
					panic("duplicate declaration " + symbol)
				}
				byName[symbol] = item
			}
		}
	}
	root := []string{"DecodeGenerateStream", "NewFrameDecoder", "newStopSequenceMatcher"}
	receiverTypes := []string{
		"FrameDecoder", "stopSequenceMatcher", "RPCError", "ProtocolEvidenceError", "UsageDetails", "AccessDenial",
		"PromptFeedbackError", "ContentPolicyError", "AbnormalFinishError", "StreamInterruptedError",
		"streamReadRecorder", "sparseJSONReader", "failedReader", "replayReader", "frameScanner",
	}
	for name := range byName {
		if receiver, _, ok := strings.Cut(name, "."); ok {
			for _, target := range receiverTypes {
				if receiver == target {
					root = append(root, name)
				}
			}
		}
	}
	selected := make(map[*declaration]bool)
	usedImports := make(map[string]string)
	for len(root) > 0 {
		name := root[len(root)-1]
		root = root[:len(root)-1]
		item := byName[name]
		if item == nil {
			panic("missing " + name)
		}
		if selected[item] {
			continue
		}
		selected[item] = true
		skip := make(map[*ast.Ident]bool)
		ast.Inspect(item.node, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				skip[n.Sel] = true
				if id, ok := n.X.(*ast.Ident); ok {
					if path := imports[item.file][id.Name]; path != "" && id.Obj == nil {
						if id.Name == "camoufoxnative" {
							root = append(root, n.Sel.Name)
						} else {
							usedImports[id.Name] = path
						}
					}
				}
			case *ast.KeyValueExpr:
				if id, ok := n.Key.(*ast.Ident); ok && id.Obj == nil {
					skip[id] = true
				}
			case *ast.Ident:
				if !skip[n] && byName[n.Name] != nil && (n.Obj == nil || n.Obj.Decl == byName[n.Name].node || declarationContains(byName[n.Name].node, n.Obj.Decl)) {
					root = append(root, n.Name)
				}
			}
			return true
		})
	}
	var ordered []*declaration
	for item := range selected {
		ordered = append(ordered, item)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].node.Pos() < ordered[j].node.Pos() })
	var aliases []string
	for alias := range usedImports {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	var out bytes.Buffer
	out.WriteString("// Code generated from AIStudio2API for an offline migration probe. DO NOT EDIT.\npackage core\nimport (\n")
	for _, alias := range aliases {
		path := usedImports[alias]
		fmt.Fprintf(&out, "%s %q\n", alias, path)
	}
	out.WriteString(")\n")
	var manifest []sourceLine
	for _, item := range ordered {
		var snippet bytes.Buffer
		check(format.Node(&snippet, set, item.node))
		out.WriteString(strings.ReplaceAll(snippet.String(), "camoufoxnative.", ""))
		out.WriteString("\n\n")
		for _, symbol := range names(item.node) {
			manifest = append(manifest, sourceLine{Symbol: symbol, File: "internal/" + filepath.Base(filepath.Dir(item.file)) + "/" + filepath.Base(item.file), Line: set.Position(item.node.Pos()).Line})
		}
	}
	formatted, err := format.Source(out.Bytes())
	check(err)
	check(os.MkdirAll(os.Args[2], 0700))
	check(os.WriteFile(filepath.Join(os.Args[2], "upstream_receive.go"), formatted, 0600))
	raw, err := json.MarshalIndent(manifest, "", "  ")
	check(err)
	check(os.WriteFile(filepath.Join(os.Args[2], "sources.json"), append(raw, '\n'), 0600))
	fmt.Printf("%d lines, %d declarations, %d imports\n", bytes.Count(formatted, []byte("\n")), len(ordered), len(aliases))
}

func names(node ast.Decl) []string {
	switch node := node.(type) {
	case *ast.FuncDecl:
		name := node.Name.Name
		if node.Recv != nil {
			field := node.Recv.List[0].Type
			if ptr, ok := field.(*ast.StarExpr); ok {
				field = ptr.X
			}
			id, ok := field.(*ast.Ident)
			if !ok {
				return nil
			}
			name = id.Name + "." + name
		}
		return []string{name}
	case *ast.GenDecl:
		var out []string
		for _, spec := range node.Specs {
			switch spec := spec.(type) {
			case *ast.TypeSpec:
				out = append(out, spec.Name.Name)
			case *ast.ValueSpec:
				for _, name := range spec.Names {
					if name.Name != "_" {
						out = append(out, name.Name)
					}
				}
			}
		}
		return out
	}
	return nil
}

func declarationContains(node ast.Decl, child any) bool {
	group, ok := node.(*ast.GenDecl)
	if !ok {
		return false
	}
	for _, spec := range group.Specs {
		if spec == child {
			return true
		}
	}
	return false
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
