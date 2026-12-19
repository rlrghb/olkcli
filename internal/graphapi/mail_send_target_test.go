package graphapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// SendMessage must reject a nil options struct rather than send an empty message.
func TestSendMessage_NilOptionsRejected(t *testing.T) {
	t.Parallel()
	c := &Client{}
	err := c.SendMessage(context.Background(), "", nil)
	if err == nil || !strings.Contains(err.Error(), "send options are required") {
		t.Fatalf("want a nil-options error, got %v", err)
	}
}

// The send guard must still win over everything else, including a target.
func TestSendMessage_NoSendGuardBeatsTarget(t *testing.T) {
	t.Parallel()
	c := &Client{}
	c.SetGuards(false, true)
	err := c.SendMessage(context.Background(), "shared@example.com", &SendMessageOptions{Subject: "s"})
	if err == nil {
		t.Fatal("expected --no-send to block a send to a shared mailbox target")
	}
}

// An invalid importance is rejected before any network call, for a shared
// target just as for the caller's own mailbox.
func TestSendMessage_InvalidImportanceRejected(t *testing.T) {
	t.Parallel()
	c := &Client{}
	err := c.SendMessage(context.Background(), "", &SendMessageOptions{
		Subject:    "s",
		To:         []string{"someone@example.com"},
		Importance: "urgent",
	})
	if err == nil || !strings.Contains(err.Error(), "invalid importance") {
		t.Fatalf("want an importance error, got %v", err)
	}
}

func TestSendMessage_OversizeAttachmentsRejected(t *testing.T) {
	t.Parallel()
	c := &Client{}

	t.Run("single attachment at 3 MB limit", func(t *testing.T) {
		err := c.SendMessage(context.Background(), "", &SendMessageOptions{
			Subject: "s",
			To:      []string{"someone@example.com"},
			Attachments: []AttachmentInput{{
				Name:        "large.bin",
				ContentType: "application/octet-stream",
				Content:     make([]byte, MaxInlineAttachmentBytes),
			}},
		})
		if err == nil || !strings.Contains(err.Error(), "under 3 MB") {
			t.Fatalf("want under 3 MB error, got %v", err)
		}
	})

	t.Run("combined attachments at or over 3 MB limit", func(t *testing.T) {
		err := c.SendMessage(context.Background(), "", &SendMessageOptions{
			Subject: "s",
			To:      []string{"someone@example.com"},
			Attachments: []AttachmentInput{
				{
					Name:        "part1.bin",
					ContentType: "application/octet-stream",
					Content:     make([]byte, 2<<20),
				},
				{
					Name:        "part2.bin",
					ContentType: "application/octet-stream",
					Content:     make([]byte, 2<<20),
				},
			},
		})
		if err == nil || !strings.Contains(err.Error(), "under 3 MB") {
			t.Fatalf("want under 3 MB error, got %v", err)
		}
	})
}

func TestSendMessage_SerializedRequestLimit(t *testing.T) {
	t.Parallel()
	t.Run("3 MiB minus 1 byte raw attachment exceeds 4 MiB serialized limit", func(t *testing.T) {
		calls := 0
		c := testGraphClient(t, func(req *http.Request) *http.Response {
			calls++
			return graphEmptyResponse(req)
		})
		err := c.SendMessage(context.Background(), "", &SendMessageOptions{
			Subject: "s",
			Body:    "b",
			To:      []string{"someone@example.com"},
			Attachments: []AttachmentInput{{
				Name:        "almost-3mb.bin",
				ContentType: "application/octet-stream",
				Content:     make([]byte, MaxInlineAttachmentBytes-1),
			}},
		})
		if err == nil || !strings.Contains(err.Error(), "under 4 MB") || calls != 0 {
			t.Fatalf("err = %v, calls = %d; want under-4-MB error and 0 calls", err, calls)
		}
	})

	t.Run("exact serialized 4 MiB boundary", func(t *testing.T) {
		att := AttachmentInput{
			Name:        "boundary.bin",
			ContentType: "application/octet-stream",
			Content:     make([]byte, 3145000),
		}
		baseOpts := &SendMessageOptions{
			Subject:     "s",
			Body:        "",
			To:          []string{"someone@example.com"},
			Attachments: []AttachmentInput{att},
		}

		var capturedLen int
		calls := 0
		c := testGraphClient(t, func(req *http.Request) *http.Response {
			calls++
			bodyBytes, readErr := io.ReadAll(req.Body)
			if readErr != nil {
				t.Fatalf("reading request body: %v", readErr)
			}
			capturedLen = len(bodyBytes)
			return graphEmptyResponse(req)
		})

		sendBody, err := c.buildAndValidateSendMailBody(baseOpts)
		if err != nil {
			t.Fatalf("unexpected base validation error: %v", err)
		}
		basePayload, err := c.marshalSendMailBody(sendBody)
		if err != nil {
			t.Fatalf("marshaling base payload: %v", err)
		}
		baseLen := len(basePayload)

		maxFitBodyLen := MaxSendMailRequestBytes - 1 - baseLen
		if maxFitBodyLen <= 0 {
			t.Fatalf("expected positive remaining headroom, got %d (baseLen=%d)", maxFitBodyLen, baseLen)
		}

		maxOpts := &SendMessageOptions{
			Subject:     baseOpts.Subject,
			Body:        strings.Repeat("a", maxFitBodyLen),
			To:          baseOpts.To,
			Attachments: baseOpts.Attachments,
		}
		if err := c.SendMessage(context.Background(), "", maxOpts); err != nil {
			t.Fatalf("SendMessage at MaxSendMailRequestBytes-1 failed: %v", err)
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1", calls)
		}
		if capturedLen != MaxSendMailRequestBytes-1 {
			t.Fatalf("serialized request length = %d, want %d", capturedLen, MaxSendMailRequestBytes-1)
		}

		overOpts := &SendMessageOptions{
			Subject:     baseOpts.Subject,
			Body:        strings.Repeat("a", maxFitBodyLen+1),
			To:          baseOpts.To,
			Attachments: baseOpts.Attachments,
		}
		err = c.SendMessage(context.Background(), "", overOpts)
		if err == nil || !strings.Contains(err.Error(), "under 4 MB") || calls != 1 {
			t.Fatalf("err = %v, calls = %d; want under-4-MB error and no additional HTTP call", err, calls)
		}
	})
}
