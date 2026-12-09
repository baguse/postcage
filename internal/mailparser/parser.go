package mailparser

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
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

	parsed.From = decodeHeader(msg.Header.Get("From"))
	parsed.To = msg.Header["To"]
	parsed.CC = msg.Header["Cc"]
	parsed.Subject = decodeHeader(msg.Header.Get("Subject"))

	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		mediaType = "text/plain"
	}

	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return nil, err
	}

	// Decode based on Content-Transfer-Encoding
	transferEnc := msg.Header.Get("Content-Transfer-Encoding")
	body = decodePart(body, transferEnc)

	switch {
	case strings.HasPrefix(mediaType, "multipart/"):
		parsed.HTMLBody, parsed.TextBody, parsed.Attachments = parseMultipart(body, params["boundary"])
	case mediaType == "text/html":
		parsed.HTMLBody = cleanText(string(body))
	default:
		parsed.TextBody = cleanText(string(body))
	}

	return parsed, nil
}

func decodeHeader(val string) string {
	if val == "" {
		return ""
	}
	dec := new(mime.WordDecoder)
	if decoded, err := dec.DecodeHeader(val); err == nil {
		return decoded
	}
	return val
}

func decodePart(data []byte, transferEnc string) []byte {
	switch strings.ToLower(transferEnc) {
	case "base64":
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
		if err == nil {
			return decoded
		}
	case "quoted-printable":
		decoded, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(data)))
		if err == nil {
			return decoded
		}
	}
	return data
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

		// Handle attachments
		if strings.Contains(contentDisp, "attachment") || strings.Contains(contentDisp, "filename") {
			mediaType, _, _ := mime.ParseMediaType(contentType)
			if mediaType == "" {
				mediaType = "application/octet-stream"
			}

			filename := extractFilename(part.FileName(), contentDisp)
			data, _ := io.ReadAll(part)
			data = decodePart(data, transferEnc)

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
			subBody, _ := io.ReadAll(part)
			subBoundary := extractBoundary(contentType)
			_, _, subAttachments := parseMultipart(subBody, subBoundary)
			attachments = append(attachments, subAttachments...)
			continue
		}

		// Handle body parts
		data, _ := io.ReadAll(part)
		data = decodePart(data, transferEnc)

		if strings.HasPrefix(mediaType, "text/html") {
			html = cleanText(string(data))
		} else if strings.HasPrefix(mediaType, "text/plain") && text == "" {
			text = cleanText(string(data))
		}
	}

	return html, text, attachments
}

func extractBoundary(contentType string) string {
	_, params, _ := mime.ParseMediaType(contentType)
	return params["boundary"]
}

func cleanText(s string) string {
	s = strings.TrimPrefix(s, "\xef\xbb\xbf")
	s = strings.TrimPrefix(s, "\uFEFF")

	var result strings.Builder
	for _, r := range s {
		if r == '\uFEFF' || r == '\u200B' || r == '\u200C' || r == '\u200D' ||
			r == '\u2060' || r == '\u034F' || r == '\u2061' || r == '\u2062' || r == '\u2063' ||
			r == '\u200E' || r == '\u200F' || r == '\u2028' || r == '\u2029' ||
			(r >= 0xFE00 && r <= 0xFE0F) || (r >= 0x200 && r <= 0x200F) {
			continue
		}
		result.WriteRune(r)
	}
	return result.String()
}

func extractFilename(headerFilename, contentDisp string) string {
	if headerFilename != "" {
		return headerFilename
	}

	if idx := strings.Index(contentDisp, "filename="); idx != -1 {
		filename := contentDisp[idx+9:]
		filename = strings.Trim(filename, "\"")
		return filename
	}

	return "attachment"
}
