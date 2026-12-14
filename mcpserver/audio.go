package mcpserver

import (
	"context"
	"path/filepath"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pridkett/agentterm/audio"
	"github.com/pridkett/agentterm/term"
)

type audioIn struct {
	Last int    `json:"last,omitempty" jsonschema:"only the most recent N commands (default 50)"`
	JSON bool   `json:"json,omitempty" jsonschema:"return the full report as JSON (agentterm.audio.v1): events, clips and what is playing"`
	Out  string `json:"out_dir,omitempty" jsonschema:"also save every uploaded clip (.ogg, or .wav for PCM) and audio.json in this directory"`
}

func (s *Server) audioLog(ctx context.Context, in audioIn) (*mcp.CallToolResult, error) {
	t, err := s.current()
	if err != nil {
		return nil, err
	}
	if in.Last <= 0 {
		in.Last = 50
	}
	r := t.Audio()
	if in.Out != "" {
		if err := r.Save(in.Out); err != nil {
			return nil, err
		}
	}
	text := r.Text(in.Last)
	if in.Out != "" {
		text += "saved " + filepath.Join(in.Out, audio.ManifestFile) + "\n"
	}
	if in.JSON {
		text = string(r.JSON())
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
}

// markSound notes where the audio log stands before input is sent.
func (s *Server) markSound(t *term.Terminal) {
	n := t.AudioSeq()
	s.mu.Lock()
	s.soundMark = n
	s.mu.Unlock()
}

func (s *Server) mark() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.soundMark
}
