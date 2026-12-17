package acp

import (
	"encoding/base64"
	"errors"

	sdk "github.com/coder/acp-go-sdk"
)

var (
	ErrImageUnsupported = errors.New("agent does not support image attachments")
	ErrPDFUnsupported   = errors.New("agent does not support PDF attachments")
)

// CheckAttachment uses only this process's initialize response.
func (s *Session) CheckAttachment(mime string) error {
	switch mime {
	case "":
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		if !s.images {
			return ErrImageUnsupported
		}
	case "application/pdf":
		if !s.pdfs {
			return ErrPDFUnsupported
		}
	default:
		return errInvalid
	}
	return nil
}

// Plain text is the ACP baseline. Keep each context's URI and untrusted
// data boundaries together even when the agent can't take a resource.
func (s *Session) textResource(uri, text string) sdk.ContentBlock {
	if !s.embedded {
		return sdk.TextBlock(uri + "\n" + text)
	}
	return sdk.ResourceBlock(sdk.EmbeddedResourceResource{
		TextResourceContents: &sdk.TextResourceContents{Uri: uri, Text: text},
	})
}

func (s *Session) promptBlocks(text string, resources []Resource) ([]sdk.ContentBlock, error) {
	blocks := make([]sdk.ContentBlock, 0, 2+len(resources))
	if text != "" {
		blocks = append(blocks, sdk.TextBlock(s.outbound(text)))
	}
	for _, r := range resources {
		if r.URI == "" || (r.MIME == "") != (len(r.Data) == 0) || r.MIME != "" && r.Text != "" {
			return nil, errInvalid
		}
		if err := s.CheckAttachment(r.MIME); err != nil {
			return nil, err
		}
		switch r.MIME {
		case "":
			blocks = append(blocks, s.textResource(s.outbound(r.URI), s.outbound(r.Text)))
		case "application/pdf":
			blocks = append(blocks, sdk.ResourceBlock(sdk.EmbeddedResourceResource{
				BlobResourceContents: &sdk.BlobResourceContents{
					Uri: s.outbound(r.URI), MimeType: &r.MIME, Blob: base64.StdEncoding.EncodeToString(r.Data),
				},
			}))
		default:
			blocks = append(blocks, sdk.ImageBlock(base64.StdEncoding.EncodeToString(r.Data), r.MIME))
		}
	}
	if len(blocks) == 0 {
		return nil, errors.New("empty prompt")
	}
	return blocks, nil
}
