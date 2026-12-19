package tools

import (
	"encoding/json"
	"testing"
)

func FuzzDecodeArgs(f *testing.F) {
	for _, seed := range []string{
		`{}`,
		`null`,
		`[]`,
		`"text"`,
		`{"path":"a.go"}`,
		`{"path":"a.go","content":"x\n"}`,
		`{"query":"x","max_results":5}`,
		`{"path":"a\x00b"}`,
		`{`,
		"",
	} {
		f.Add([]byte(seed))
	}
	type args struct {
		Path       string `json:"path"`
		Content    string `json:"content"`
		Query      string `json:"query"`
		MaxResults int    `json:"max_results"`
		StartLine  int    `json:"start_line"`
		EndLine    int    `json:"end_line"`
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var a args
		_ = decodeArgs(json.RawMessage(data), &a)
	})
}
