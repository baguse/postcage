package mailparser

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
)

type AttachmentData struct {
	Filename string
	MimeType string
	Size     int
	Data     []byte
}

type ParsedEmail struct {
	From        string
	To          []string
	CC          []string
	Subject     string
	HTMLBody    string
	TextBody    string
	Raw         []byte
	Headers     mail.Header
	Attachments []AttachmentData
}

func Parse(raw []byte) (*ParsedEmail, error) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}

	parsed := &ParsedEmail{
		Headers: msg.Header,
		Raw:     raw,
	}

	parsed.From = msg.Header.Get("From")
	parsed.To = msg.Header["To"]
	parsed.CC = msg.Header["Cc"]
	parsed.Subject = msg.Header.Get("Subject")

	// Parse body
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		mediaType = "text/plain"
	}

	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return nil, err
	}

	switch {
	case strings.HasPrefix(mediaType, "multipart/"):
		parsed.HTMLBody, parsed.TextBody, parsed.Attachments = parseMultipart(body, params["boundary"])
	case mediaType == "text/html":
		parsed.HTMLBody = string(body)
	default:
		parsed.TextBody = string(body)
	}

	return parsed, nil
}

func parseMultipart(body []byte, boundary string) (html, text string, attachments []AttachmentData) {
	if boundary == "" {
		return "", string(body), nil
	}

	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := reader.NextPart()
		if err != nil {
			break
		}

		contentType := part.Header.Get("Content-Type")
		contentDisp := part.Header.Get("Content-Disposition")
		transferEnc := part.Header.Get("Content-Transfer-Encoding")

		if strings.Contains(contentDisp, "attachment") || strings.Contains(contentDisp, "filename") {
			// Parse attachment
			mediaType, _, _ := mime.ParseMediaType(contentType)
			if mediaType == "" {
				mediaType = "application/octet-stream"
			}

			filename := extractFilename(part.FileName(), contentDisp)
			data, _ := io.ReadAll(part)

			if transferEnc == "base64" {
				decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
				if err == nil {
					data = decoded
				}
			}

			attachments = append(attachments, AttachmentData{
				Filename: filename,
				MimeType: mediaType,
				Size:     len(data),
				Data:     data,
			})
			continue
		}

		mediaType, _, _ := mime.ParseMediaType(contentType)

		// Handle nested multipart
		if strings.HasPrefix(mediaType, "multipart/") {
			_, _, subAttachments := parseMultipart(body, extractBoundary(contentType))
			attachments = append(attachments, subAttachments...)
			continue
		}

		data, _ := io.ReadAll(part)
		if transferEnc == "base64" {
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
			if err == nil {
				data = decoded
			}
		}

		if strings.HasPrefix(mediaType, "text/html") {
			html = string(data)
		} else if strings.HasPrefix(mediaType, "text/plain") && text == "" {
			text = string(data)
		}
	}

	return html, text, attachments
}

func extractBoundary(contentType string) string {
	_, params, _ := mime.ParseMediaType(contentType)
	return params["boundary"]
}

func extractFilename(headerFilename, contentDisp string) string {
	if headerFilename != "" {
		return headerFilename
	}

	// Try to extract from Content-Disposition header
	if idx := strings.Index(contentDisp, "filename="); idx != -1 {
		filename := contentDisp[idx+9:]
		filename = strings.Trim(filename, "\"")
		return filename
	}

	return "attachment"
}
