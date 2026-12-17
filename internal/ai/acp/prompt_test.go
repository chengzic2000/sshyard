package acp

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Licoy/sshyard/internal/ai/agent"
)

func TestPromptImageWithoutEmbeddedContext(t *testing.T) {
	s := mustStart(t, "image\n---\n", Config{Gate: &fixedGate{}, Redact: true})
	resources := []Resource{
		{URI: "sshyard://conversation", Text: "Earlier question"},
		{URI: "sshyard://host", Text: "Host: example"},
		{URI: "sshyard://terminal", Text: agent.WrapUntrusted("terminal", "ordinary\npassword=example-secret")},
		{URI: "sshyard://attachment/1/log.txt", Text: agent.WrapUntrusted("file log.txt", "some text")},
		{URI: "sshyard://attachment/2/shot.webp", MIME: "image/webp", Data: []byte{255, 0, 1}},
	}
	if _, err := s.Prompt(t.Context(), "read this", resources); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	d := s.Diagnostics()
	for _, want := range []string{"prompt text text text text text text image\n", "sshyard://instructions", "sshyard://conversation", "Earlier question",
		"sshyard://host", "sshyard://terminal", "ordinary", "sshyard://attachment/1/log.txt", "some text", "[REDACTED]"} {
		if !strings.Contains(d, want) {
			t.Fatalf("text context missing %q", want)
		}
	}
	if strings.Contains(d, "example-secret") || strings.Count(d, "</untrusted-data>") != 2 {
		t.Fatal("lost redaction or untrusted data boundaries")
	}
}

func TestPromptAttachmentBlocks(t *testing.T) {
	image := Resource{URI: "sshyard://attachment/1/shot.png", MIME: "image/png", Data: []byte{137, 80, 78, 71, 0, 255}}
	pdf := Resource{URI: "sshyard://attachment/2/a%20b.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.7\n\x00\xff")}
	for _, tc := range []struct {
		name, kind, script string
		files              []Resource
		blocks             string
	}{
		{"image without embedded context", "custom", "image", []Resource{image}, "text image"},
		{"configured Claude", "claude", "embedded", []Resource{pdf}, "blob"},
		{"custom Claude command", "custom", "agent-name @agentclientprotocol/claude-agent-acp\nimage\nembedded", []Resource{image, pdf}, "resource image blob"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := mustStart(t, tc.script+"\n---\n", Config{Gate: &fixedGate{}, Type: tc.kind, Redact: true})
			if reason, err := s.Prompt(t.Context(), "", tc.files); err != nil || reason != "end_turn" {
				t.Fatalf("attachment-only prompt: %q, %v", reason, err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			d := s.Diagnostics()
			if !strings.Contains(d, "prompt "+tc.blocks+"\n") {
				t.Fatalf("expected block sequence %q", tc.blocks)
			}
			for _, f := range tc.files {
				if !strings.Contains(d, fmt.Sprintf("prompt-binary %s %x", f.MIME, sha256.Sum256(f.Data))) {
					t.Fatalf("%s bytes changed in transit", f.MIME)
				}
				if f.MIME == "application/pdf" && !strings.Contains(d, "prompt-blob "+f.URI) {
					t.Fatal("missing PDF URI")
				}
			}
		})
	}
}

func TestPromptUnsupportedAttachmentsSendNothing(t *testing.T) {
	image := Resource{URI: "sshyard://attachment/1/image", MIME: "image/jpeg", Data: []byte{0, 1}}
	pdf := Resource{URI: "sshyard://attachment/2/pdf", MIME: "application/pdf", Data: []byte("%PDF-")}
	for _, tc := range []struct {
		name, kind, script string
		files              []Resource
		want               error
	}{
		{"missing image capability", "custom", "embedded", []Resource{image}, ErrImageUnsupported},
		{"no embedded context", "claude", "image", []Resource{image, pdf}, ErrPDFUnsupported},
		{"unknown adapter", "custom", "image\nembedded", []Resource{image, pdf}, ErrPDFUnsupported},
		{"Codex despite Claude config", "claude", "agent-name @agentclientprotocol/codex-acp\nimage\nembedded", []Resource{image, pdf}, ErrPDFUnsupported},
		{"unrecognized file", "claude", "image\nembedded", []Resource{{URI: pdf.URI, MIME: "application/octet-stream", Data: pdf.Data}}, errInvalid},
		{"invalid binary", "custom", "image", []Resource{{URI: image.URI, MIME: image.MIME}}, errInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var called bool
			s := mustStart(t, tc.script+"\n---\n", Config{Gate: &fixedGate{}, Type: tc.kind,
				BeforePrompt: func(context.Context) error { called = true; return nil }})
			if _, err := s.Prompt(t.Context(), "do not send", tc.files); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if called || strings.Contains(s.Diagnostics(), "prompt ") {
				t.Fatal("a rejected draft was committed or sent")
			}
		})
	}
}
