package lsp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	"github.com/Liphium/pgo/checker"
	"golang.org/x/tools/go/packages"
)

// Server is a minimal Language Server Protocol server for pgo diagnostics and quick fixes.
type Server struct {
	in    *bufio.Reader
	out   io.Writer
	outMu sync.Mutex

	rootDir    string
	lastByFile map[string][]checker.Violation
}

// Run starts the pgo LSP server over the given reader/writer (typically os.Stdin and os.Stdout).
func Run(in io.Reader, out io.Writer) error {
	s := &Server{
		in:         bufio.NewReader(in),
		out:        out,
		lastByFile: make(map[string][]checker.Violation),
	}
	return s.serve()
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *Server) serve() error {
	for {
		body, err := s.readMessage()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}

		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			continue
		}

		switch msg.Method {
		case "initialize":
			s.handleInitialize(msg)
		case "initialized":
			// No-op.
		case "shutdown":
			s.sendResult(msg.ID, nil)
		case "exit":
			return nil
		case "textDocument/didOpen":
			s.handleDidOpen(msg.Params)
		case "textDocument/didSave":
			s.handleDidSave(msg.Params)
		case "textDocument/codeAction":
			s.handleCodeAction(msg)
		default:
			if len(msg.ID) > 0 {
				s.sendResult(msg.ID, nil)
			}
		}
	}
}

func (s *Server) handleInitialize(msg rpcMessage) {
	var params struct {
		RootURI string `json:"rootUri"`
	}
	_ = json.Unmarshal(msg.Params, &params)
	if params.RootURI != "" {
		s.rootDir = uriToPath(params.RootURI)
	}

	result := map[string]any{
		"capabilities": map[string]any{
			"textDocumentSync": map[string]any{
				"openClose": true,
				"change":    0,
				"save":      true,
			},
			"codeActionProvider": map[string]any{
				"codeActionKinds": []string{"quickfix"},
			},
		},
		"serverInfo": map[string]any{
			"name": "pgo",
		},
	}
	s.sendResult(msg.ID, result)
}

func (s *Server) handleDidOpen(raw json.RawMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return
	}
	s.checkFile(params.TextDocument.URI)
}

func (s *Server) handleDidSave(raw json.RawMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return
	}
	s.checkFile(params.TextDocument.URI)
}

func (s *Server) checkFile(uri string) {
	filePath := uriToPath(uri)
	if filePath == "" || !strings.HasSuffix(filePath, ".go") {
		return
	}

	dir := filepath.Dir(filePath)
	pkgs, err := packages.Load(&packages.Config{
		Mode: packages.LoadAllSyntax | packages.NeedModule,
		Dir:  dir,
	}, ".")
	if err != nil || len(pkgs) == 0 {
		return
	}

	violations := checker.CheckPlacement(pkgs)
	idx := checker.NewIndex()
	idx.UpdatePackages(pkgs)
	for _, pkg := range pkgs {
		if pkg != nil && len(pkg.Errors) == 0 {
			violations = append(violations, idx.CheckAffected(pkg.PkgPath)...)
		}
	}

	byFile := make(map[string][]checker.Violation)
	// Always clear diagnostics for files in the checked package even when there are 0 violations.
	for _, pkg := range pkgs {
		if pkg == nil {
			continue
		}
		for _, f := range pkg.GoFiles {
			byFile[f] = nil
		}
	}
	for _, v := range violations {
		if v.Position.Filename != "" {
			byFile[v.Position.Filename] = append(byFile[v.Position.Filename], v)
		}
	}

	for file, fileViolations := range byFile {
		s.lastByFile[file] = fileViolations
		s.publishDiagnostics(pathToURI(file), fileViolations)
	}

	pkgs = nil
	idx = nil
	debug.FreeOSMemory()
}

func (s *Server) publishDiagnostics(uri string, violations []checker.Violation) {
	diags := make([]map[string]any, 0, len(violations))
	for _, v := range violations {
		msg := v.Message
		if len(v.Allowed) > 0 {
			msg += fmt.Sprintf("\nallowed: %s", strings.Join(v.Allowed, ", "))
		}
		if v.Suggestion != "" {
			msg += fmt.Sprintf("\nhint: add %s", v.Suggestion)
		}
		severity := 1 // Error
		if v.Warning {
			severity = 2 // Warning
		}
		diags = append(diags, map[string]any{
			"range":    toLSPRange(v),
			"severity": severity,
			"source":   "pgo",
			"message":  msg,
		})
	}

	s.sendNotification("textDocument/publishDiagnostics", map[string]any{
		"uri":         uri,
		"diagnostics": diags,
	})
}

func (s *Server) handleCodeAction(msg rpcMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Range lspRange `json:"range"`
	}
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		s.sendResult(msg.ID, []any{})
		return
	}

	filePath := uriToPath(params.TextDocument.URI)
	violations := s.lastByFile[filePath]

	overlappingFuncs := make([]string, 0)
	seenFuncs := make(map[string]bool)
	for _, v := range violations {
		if v.Suggestion == "" || !v.InsertPos.IsValid() {
			continue
		}
		if !rangesOverlap(toLSPRange(v), params.Range) {
			continue
		}
		if v.Func != "" && !seenFuncs[v.Func] {
			seenFuncs[v.Func] = true
			overlappingFuncs = append(overlappingFuncs, v.Func)
		}
	}

	actions := make([]map[string]any, 0)
	hasAddAll := make(map[string]bool)
	for _, fnName := range overlappingFuncs {
		if action, ok := buildAddAllAction(params.TextDocument.URI, fnName, violations); ok {
			actions = append(actions, action)
			hasAddAll[fnName] = true
		}
	}

	seen := make(map[string]bool)
	for _, v := range violations {
		if v.Suggestion == "" || !v.InsertPos.IsValid() || hasAddAll[v.Func] {
			continue
		}
		if !rangesOverlap(toLSPRange(v), params.Range) {
			continue
		}

		key := fmt.Sprintf("%d:%d:%s", v.InsertPos.Line, v.InsertPos.Column, v.Suggestion)
		if seen[key] {
			continue
		}
		seen[key] = true

		insertLine := max(0, v.InsertPos.Line-1)
		insertCol := max(0, v.InsertPos.Column-1)
		newText := v.InsertText
		if newText == "" {
			insertCol = 0
			newText = "\t" + v.Suggestion + "\n"
		}
		editRange := lspRange{
			Start: lspPosition{Line: insertLine, Character: insertCol},
			End:   lspPosition{Line: insertLine, Character: insertCol},
		}

		actions = append(actions, map[string]any{
			"title": fmt.Sprintf("Add %s", v.Suggestion),
			"kind":  "quickfix",
			"edit": map[string]any{
				"changes": map[string]any{
					params.TextDocument.URI: []map[string]any{
						{
							"range":   editRange,
							"newText": newText,
						},
					},
				},
			},
		})
	}

	s.sendResult(msg.ID, actions)
}

func buildAddAllAction(uri, fnName string, violations []checker.Violation) (map[string]any, bool) {
	seen := make(map[string]bool)
	var allowLines []string
	var newLibs []string
	var appendLibs []string
	var lineInsertPos, libInsertPos checker.Violation
	appendHasArgs := false

	for _, v := range violations {
		if v.Func != fnName || v.Suggestion == "" || !v.InsertPos.IsValid() {
			continue
		}
		if seen[v.Suggestion] {
			continue
		}
		seen[v.Suggestion] = true

		if strings.HasPrefix(v.Suggestion, "pgo.AllowLib(") && v.Missing != "" {
			if v.InsertText != "" {
				if len(appendLibs) == 0 {
					libInsertPos = v
					appendHasArgs = strings.HasPrefix(v.InsertText, ",")
				}
				appendLibs = append(appendLibs, v.Missing)
			} else {
				if !lineInsertPos.InsertPos.IsValid() {
					lineInsertPos = v
				}
				newLibs = append(newLibs, v.Missing)
			}
			continue
		}

		if !lineInsertPos.InsertPos.IsValid() {
			lineInsertPos = v
		}
		allowLines = append(allowLines, v.Suggestion)
	}

	if len(allowLines)+len(newLibs)+len(appendLibs) <= 1 {
		return nil, false
	}

	var edits []map[string]any
	if len(appendLibs) > 0 {
		quoted := make([]string, len(appendLibs))
		for i, lib := range appendLibs {
			quoted[i] = fmt.Sprintf("%q", lib)
		}
		newText := strings.Join(quoted, ", ")
		if appendHasArgs {
			newText = ", " + newText
		}
		line := max(0, libInsertPos.InsertPos.Line-1)
		col := max(0, libInsertPos.InsertPos.Column-1)
		edits = append(edits, map[string]any{
			"range": lspRange{
				Start: lspPosition{Line: line, Character: col},
				End:   lspPosition{Line: line, Character: col},
			},
			"newText": newText,
		})
	}

	var lines []string
	lines = append(lines, allowLines...)
	if len(newLibs) > 0 {
		quoted := make([]string, len(newLibs))
		for i, lib := range newLibs {
			quoted[i] = fmt.Sprintf("%q", lib)
		}
		lines = append(lines, fmt.Sprintf("pgo.AllowLib(%s)", strings.Join(quoted, ", ")))
	}
	if len(lines) > 0 {
		var sb strings.Builder
		for _, l := range lines {
			sb.WriteString("\t")
			sb.WriteString(l)
			sb.WriteString("\n")
		}
		line := max(0, lineInsertPos.InsertPos.Line-1)
		edits = append(edits, map[string]any{
			"range": lspRange{
				Start: lspPosition{Line: line, Character: 0},
				End:   lspPosition{Line: line, Character: 0},
			},
			"newText": sb.String(),
		})
	}

	return map[string]any{
		"title": fmt.Sprintf("Add all missing permissions to %s", fnName),
		"kind":  "quickfix",
		"edit": map[string]any{
			"changes": map[string]any{
				uri: edits,
			},
		},
	}, true
}

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

func toLSPRange(v checker.Violation) lspRange {
	startLine := max(0, v.Position.Line-1)
	startCol := max(0, v.Position.Column-1)
	endLine := startLine
	endCol := startCol + 1
	if v.End.IsValid() {
		endLine = max(0, v.End.Line-1)
		endCol = max(0, v.End.Column-1)
	}
	return lspRange{
		Start: lspPosition{Line: startLine, Character: startCol},
		End:   lspPosition{Line: endLine, Character: endCol},
	}
}

func rangesOverlap(a, b lspRange) bool {
	if a.End.Line < b.Start.Line || b.End.Line < a.Start.Line {
		return false
	}
	if a.End.Line == b.Start.Line && a.End.Character < b.Start.Character {
		return false
	}
	if b.End.Line == a.Start.Line && b.End.Character < a.Start.Character {
		return false
	}
	return true
}

func (s *Server) readMessage() ([]byte, error) {
	contentLength := 0
	for {
		line, err := s.in.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), "content-length:") {
			val := strings.TrimSpace(line[len("content-length:"):])
			n, err := strconv.Atoi(val)
			if err != nil {
				return nil, err
			}
			contentLength = n
		}
	}
	if contentLength <= 0 {
		return nil, io.EOF
	}
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(s.in, body); err != nil {
		return nil, err
	}
	return body, nil
}

func (s *Server) sendResult(id json.RawMessage, result any) {
	s.writeMessage(rpcMessage{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
}

func (s *Server) sendNotification(method string, params any) {
	raw, _ := json.Marshal(params)
	s.writeMessage(rpcMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  raw,
	})
}

func (s *Server) writeMessage(msg rpcMessage) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n%s", len(data), data)
}

func uriToPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	return u.Path
}

func pathToURI(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	return (&url.URL{Scheme: "file", Path: abs}).String()
}
