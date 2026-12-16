package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	readSampleSize = 8000
	// maxReadLineBytes bounds one output line so a minified or generated file
	// cannot fill the whole result with a single line.
	maxReadLineBytes = MaxOutputBytes
)

var readFileSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File path relative to the project root."},
    "start_line": {"type": "integer", "description": "First line to return (1-based, inclusive)."},
    "end_line": {"type": "integer", "description": "Last line to return (1-based, inclusive)."}
  },
  "required": ["path"]
}`)

type readFileArgs struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// ReadFile implements the read_file tool.
type ReadFile struct{}

// NewReadFile returns a read_file tool.
func NewReadFile() ReadFile { return ReadFile{} }

// Name implements Tool.
func (ReadFile) Name() string { return "read_file" }

// Description implements Tool.
func (ReadFile) Description() string {
	return "Read a text file inside the project. Use start_line and end_line to read a specific range. Binary files are refused."
}

// Schema implements Tool.
func (ReadFile) Schema() json.RawMessage { return readFileSchema }

// Permission implements Tool.
func (ReadFile) Permission() PermissionClass { return PermRead }

// Execute implements Tool.
func (ReadFile) Execute(ctx context.Context, args json.RawMessage, env ToolEnv) (Result, error) {
	var a readFileArgs
	if err := decodeArgs(args, &a); err != nil {
		return Result{}, err
	}
	if a.StartLine < 0 {
		return Result{}, errors.New("start_line must be 1 or greater")
	}
	if a.StartLine == 0 {
		a.StartLine = 1
	}
	if a.EndLine != 0 && a.EndLine < a.StartLine {
		return Result{}, fmt.Errorf("end_line (%d) must be greater than or equal to start_line (%d)", a.EndLine, a.StartLine)
	}

	abs, rel, err := resolvePath(env.ProjectRoot, a.Path)
	if err != nil {
		return Result{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Result{}, fmt.Errorf("stat %s: %w", rel, err)
	}
	if info.IsDir() {
		return Result{}, fmt.Errorf("%s is a directory; use list_dir", rel)
	}
	if !info.Mode().IsRegular() {
		return Result{}, fmt.Errorf("%s is %v", rel, errNotRegular)
	}

	f, err := os.Open(abs)
	if err != nil {
		return Result{}, fmt.Errorf("open %s: %w", rel, err)
	}
	defer f.Close()

	br := bufio.NewReaderSize(f, 32<<10)
	if sample, _ := br.Peek(readSampleSize); len(sample) > 0 && !isTextSample(sample) {
		return Result{}, fmt.Errorf("%s looks like a binary file; read_file only reads text", rel)
	}

	var out strings.Builder
	var lineNo, lastLine int
	truncated := false
	for {
		if lineNo%512 == 0 {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
		}
		line, readErr := br.ReadString('\n')
		if len(line) > 0 {
			lineNo++
			if lineNo >= a.StartLine && (a.EndLine == 0 || lineNo <= a.EndLine) {
				text := strings.TrimSuffix(line, "\n")
				text = strings.TrimSuffix(text, "\r")
				if len(text) > maxReadLineBytes {
					text = trimUTF8(text, maxReadLineBytes)
					out.WriteString(text)
					out.WriteString("\n[line ")
					out.WriteString(fmt.Sprint(lineNo))
					out.WriteString(" is too long and was truncated]\n")
					truncated = true
					lastLine = lineNo
					break
				}
				if out.Len()+len(text)+1 > MaxOutputBytes {
					truncated = true
					break
				}
				out.WriteString(text)
				out.WriteByte('\n')
				lastLine = lineNo
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return Result{}, fmt.Errorf("read %s: %w", rel, readErr)
		}
	}

	if lineNo == 0 || lastLine == 0 {
		if a.StartLine > lineNo {
			return Result{}, fmt.Errorf("start_line %d is beyond the end of %s (%d lines)", a.StartLine, rel, lineNo)
		}
	}

	if truncated && out.Len() > 0 && !strings.Contains(out.String(), "is too long and was truncated]") {
		fmt.Fprintf(&out, "[output truncated at line %d; call read_file with start_line=%d to continue]\n", lastLine, lastLine+1)
	}

	return Result{Output: out.String(), Truncated: truncated}, nil
}

// trimUTF8 cuts s to at most max bytes without splitting a UTF-8 rune.
func trimUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}
