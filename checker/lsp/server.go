package lsp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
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
	idx        *checker.Index
	lastByFile map[string][]checker.Violation
}

// Run starts the pgo LSP server over the given reader/writer (typically os.Stdin and os.Stdout).
func Run(in io.Reader, out io.Writer) error {
	s := &Server{
		in:         bufio.NewReader(in),
		out:        out,
		idx:        checker.NewIndex(),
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
		Mode: packages.LoadAllSyntax,
		Dir:  dir,
	}, ".")
	if err != nil || len(pkgs) == 0 {
		return
	}

	violations := checker.CheckPlacement(pkgs)
	s.idx.UpdatePackages(pkgs)
	for _, pkg := range pkgs {
		if pkg != nil && len(pkg.Errors) == 0 {
			violations = append(violations, s.idx.CheckAffected(pkg.PkgPath)...)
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
		diags = append(diags, map[string]any{
			"range":    toLSPRange(v),
			"severity": 1, // Error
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

	actions := make([]map[string]any, 0)
	seen := make(map[string]bool)
	for _, v := range violations {
		if v.Suggestion == "" || !v.InsertPos.IsValid() {
			continue
		}
		if !rangesOverlap(toLSPRange(v), params.Range) {
			continue
		}
		key := fmt.Sprintf("%d:%s", v.InsertPos.Line, v.Suggestion)
		if seen[key] {
			continue
		}
		seen[key] = true

		insertLine := max(0, v.InsertPos.Line-1)
		editRange := lspRange{
			Start: lspPosition{Line: insertLine, Character: 0},
			End:   lspPosition{Line: insertLine, Character: 0},
		}

		actions = append(actions, map[string]any{
			"title": fmt.Sprintf("Add %s", v.Suggestion),
			"kind":  "quickfix",
			"edit": map[string]any{
				"changes": map[string]any{
					params.TextDocument.URI: []map[string]any{
						{
							"range":   editRange,
							"newText": "\t" + v.Suggestion + "\n",
						},
					},
				},
			},
		})
	}

	s.sendResult(msg.ID, actions)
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
