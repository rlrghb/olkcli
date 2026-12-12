package cmd

import (
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/rlrghb/olkcli/internal/graphapi"
	"github.com/rlrghb/olkcli/internal/outfmt"
)

type MailSendCmd struct {
	To          []string `help:"Recipient email addresses" required:"" short:"t"`
	Subject     string   `help:"Email subject" required:"" short:"s"`
	Body        string   `help:"Email body" short:"b"`
	CC          []string `help:"CC recipients"`
	BCC         []string `help:"BCC recipients"`
	HTML        bool     `help:"Send body as HTML"`
	Attach      []string `help:"File paths to attach (sendMail request under 4 MB encoded)" type:"path"`
	Importance  string   `help:"Message importance: low|normal|high" enum:",low,normal,high" default:""`
	ReadReceipt bool     `help:"Request a read receipt"`
}

// maxBodySize is the maximum email body size (4 MB).
const maxBodySize = 4 << 20

var fallbackAttachmentMIMETypes = map[string]string{
	".csv":  "text/csv; charset=utf-8",
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".json": "application/json",
	".md":   "text/markdown; charset=utf-8",
	".ppt":  "application/vnd.ms-powerpoint",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
}

func detectAttachmentContentType(path string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
		if ct, ok := fallbackAttachmentMIMETypes[ext]; ok {
			return ct
		}
	}
	return http.DetectContentType(data)
}

func (c *MailSendCmd) Run(ctx *RunContext) error {
	target, err := resolveMailboxTarget(ctx.Flags.Mailbox)
	if err != nil {
		return err
	}

	body, err := ctx.bodyOrStdin(c.Body)
	if err != nil {
		return err
	}

	if len(body) > maxBodySize {
		return fmt.Errorf("email body exceeds maximum size of 4MB")
	}

	for _, addr := range append(append(c.To, c.CC...), c.BCC...) {
		if err := graphapi.ValidateEmail(addr); err != nil {
			return err
		}
	}

	// Input is checked before signing in, so a bad call fails fast.
	client, err := ctx.GraphClient()
	if err != nil {
		return err
	}

	// Process attachments
	var attachments []graphapi.AttachmentInput
	if len(c.Attach) > 0 {
		attachments = make([]graphapi.AttachmentInput, 0, len(c.Attach))
		var totalSize int64
		for _, path := range c.Attach {
			// Bound the file read before serializing the full sendMail payload;
			// anything >= 3 MB raw already expands past Graph's 4 MB request limit.
			remaining := int64(graphapi.MaxInlineAttachmentBytes) - 1 - totalSize
			data, err := readLocalFile(path, remaining)
			if err != nil {
				return fmt.Errorf("attachment %q (attachments must be under 3 MB raw and 4 MB encoded with message): %w", path, err)
			}

			totalSize += int64(len(data))
			if totalSize >= graphapi.MaxInlineAttachmentBytes {
				return fmt.Errorf("total attachment size must be under 3 MB (Graph simple-attachment limit)")
			}

			attachments = append(attachments, graphapi.AttachmentInput{
				Name:        filepath.Base(path),
				ContentType: detectAttachmentContentType(path, data),
				Content:     data,
			})
		}
	}

	opts := &graphapi.SendMessageOptions{
		Subject:     c.Subject,
		Body:        body,
		To:          c.To,
		CC:          c.CC,
		BCC:         c.BCC,
		IsHTML:      c.HTML,
		Attachments: attachments,
		Importance:  c.Importance,
		ReadReceipt: c.ReadReceipt,
	}
	if err := client.ValidateSendMessage(opts); err != nil {
		return err
	}

	if ctx.Flags.DryRun {
		fmt.Printf("Would send email:\n  From: %s\n  To: %s\n", describeMailbox(target), strings.Join(c.To, ", "))
		if len(c.CC) > 0 {
			fmt.Printf("  Cc: %s\n", strings.Join(c.CC, ", "))
		}
		if len(c.BCC) > 0 {
			fmt.Printf("  Bcc: %s\n", strings.Join(c.BCC, ", "))
		}
		fmt.Printf("  Subject: %s\n  Body: %s\n", outfmt.Sanitize(c.Subject), outfmt.Sanitize(body))
		if len(attachments) > 0 {
			fmt.Printf("  Attachments: %d file(s)\n", len(attachments))
		}
		return nil
	}

	err = client.SendMessage(ctx.Ctx, target, opts)
	if err != nil {
		return err
	}

	if target != "" {
		fmt.Printf("Message sent from %s.\n", target)
		return nil
	}
	fmt.Println("Message sent.")
	return nil
}
