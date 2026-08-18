package main

import (
	"fmt"
	"net/smtp"
	"strings"
)

const smtpHost = "localhost"
const smtpPort = "1025"
const username = "baguse"
const password = "1234"

func main() {
	auth := smtp.PlainAuth("", username, password, smtpHost)

	tests := []struct {
		name string
		to   string
		msg  string
	}{
		{
			name: "Plain text email",
			to:   "baguse@localhost",
			msg: strings.Join([]string{
				"From: test@example.com",
				"To: baguse@localhost",
				"Subject: Test 1 - Plain Text",
				"Content-Type: text/plain; charset=utf-8",
				"",
				"Hello! This is a plain text email.",
				"",
				"Best regards,",
				"Test Sender",
			}, "\r\n"),
		},
		{
			name: "HTML email",
			to:   "baguse@localhost",
			msg: strings.Join([]string{
				"From: test@example.com",
				"To: baguse@localhost",
				"Subject: Test 2 - HTML Email",
				"Content-Type: text/html; charset=utf-8",
				"",
				"<!DOCTYPE html>",
				"<html>",
				"<head><style>",
				"body { font-family: Arial, sans-serif; margin: 20px; }",
				"h1 { color: #e94560; }",
				".card { background: #f5f5f5; padding: 20px; border-radius: 8px; margin: 10px 0; }",
				".btn { background: #e94560; color: white; padding: 10px 20px; text-decoration: none; border-radius: 4px; display: inline-block; }",
				"</style></head>",
				"<body>",
				"<h1>Welcome to Email Sandbox</h1>",
				"<div class='card'>",
				"<p>This is an <strong>HTML email</strong> with styles.</p>",
				"<p>Features:</p>",
				"<ul>",
				"<li>Styled headers</li>",
				"<li>Card layout</li>",
				"<li>Button component</li>",
				"</ul>",
				"<a href='https://example.com' class='btn'>Click Me</a>",
				"</div>",
				"<p style='color:#666;font-size:12px;'>Sent from Email Sandbox</p>",
				"</body></html>",
			}, "\r\n"),
		},
		{
			name: "Email with CC",
			to:   "baguse@localhost",
			msg: strings.Join([]string{
				"From: test@example.com",
				"To: baguse@localhost",
				"Cc: cc1@example.com, cc2@example.com",
				"Subject: Test 3 - Email with CC",
				"Content-Type: text/plain; charset=utf-8",
				"",
				"This email has CC recipients.",
				"",
				"CC: cc1@example.com, cc2@example.com",
			}, "\r\n"),
		},
		{
			name: "Multipart alternative (plain + html)",
			to:   "baguse@localhost",
			msg: strings.Join([]string{
				"From: test@example.com",
				"To: baguse@localhost",
				"Subject: Test 4 - Multipart Alternative",
				"MIME-Version: 1.0",
				"Content-Type: multipart/alternative; boundary=boundary123",
				"",
				"--boundary123",
				"Content-Type: text/plain; charset=utf-8",
				"",
				"This is the plain text version.",
				"If you can't see HTML, you'll see this.",
				"",
				"--boundary123",
				"Content-Type: text/html; charset=utf-8",
				"",
				"<html><body>",
				"<h2 style='color:blue'>HTML Version</h2>",
				"<p>This is the <em>HTML version</em> of the email.</p>",
				"</body></html>",
				"",
				"--boundary123--",
			}, "\r\n"),
		},
		{
			name: "Email with attachment",
			to:   "baguse@localhost",
			msg: strings.Join([]string{
				"From: test@example.com",
				"To: baguse@localhost",
				"Subject: Test 5 - Email with Attachment",
				"MIME-Version: 1.0",
				"Content-Type: multipart/mixed; boundary=boundary456",
				"",
				"--boundary456",
				"Content-Type: text/plain; charset=utf-8",
				"",
				"Please see the attached file.",
				"",
				"--boundary456",
				"Content-Type: text/plain; name=\"test.txt\"",
				"Content-Disposition: attachment; filename=\"test.txt\"",
				"Content-Transfer-Encoding: base64",
				"",
				"VGhpcyBpcyBhIHRlc3QgZmlsZS4KCllvdSBjYW4gZWRpdCB0aGlzIGZpbGUgYW5kIHNhdmUgaXQgYXMgYW55dGhpbmcgeW91IHdhbnQuCgpUZXN0IGNvbnRlbnQgZm9yIGVtYWlsIHNhbmRib3gu",
				"",
				"--boundary456--",
			}, "\r\n"),
		},
		{
			name: "Quoted-printable encoded",
			to:   "baguse@localhost",
			msg: strings.Join([]string{
				"From: test@example.com",
				"To: baguse@localhost",
				"Subject: =?utf-8?q?Test_6_-_Quoted_Printable_Encoding?=",
				"MIME-Version: 1.0",
				"Content-Type: text/plain; charset=utf-8",
				"Content-Transfer-Encoding: quoted-printable",
				"",
				"Hello =E2=80=99s caf=C3=A9=2C r=C3=A9sum=C3=A9.",
				"",
				"This line has a soft break that should be joine=",
				"d with the next line.",
				"",
				"Special chars: =C2=A9 =C2=AE =E2=84=A2 =E2=80=93 =E2=80=94",
			}, "\r\n"),
		},
		{
			name: "HTML with inline styles and table",
			to:   "baguse@localhost",
			msg: strings.Join([]string{
				"From: test@example.com",
				"To: baguse@localhost",
				"Subject: Test 7 - HTML Table",
				"Content-Type: text/html; charset=utf-8",
				"",
				"<!DOCTYPE html>",
				"<html><head><style>",
				"body { font-family: 'Segoe UI', sans-serif; padding: 20px; }",
				"table { border-collapse: collapse; width: 100%; }",
				"th, td { border: 1px solid #ddd; padding: 12px; text-align: left; }",
				"th { background: #e94560; color: white; }",
				"tr:nth-child(even) { background: #f2f2f2; }",
				".footer { margin-top: 20px; padding: 10px; background: #16213e; color: white; text-align: center; }",
				"</style></head>",
				"<body>",
				"<h2>Order Summary</h2>",
				"<table>",
				"<tr><th>Item</th><th>Qty</th><th>Price</th></tr>",
				"<tr><td>Widget A</td><td>2</td><td>$10.00</td></tr>",
				"<tr><td>Widget B</td><td>1</td><td>$25.00</td></tr>",
				"<tr><td>Shipping</td><td>-</td><td>$5.00</td></tr>",
				"<tr><td colspan='2'><strong>Total</strong></td><td><strong>$50.00</strong></td></tr>",
				"</table>",
				"<div class='footer'>Thank you for your order!</div>",
				"</body></html>",
			}, "\r\n"),
		},
	}

	addr := smtpHost + ":" + smtpPort

	for i, test := range tests {
		fmt.Printf("[%d/%d] %s... ", i+1, len(tests), test.name)

		msgBytes := []byte(test.msg)
		err := smtp.SendMail(addr, auth, "test@example.com", []string{test.to}, msgBytes)
		if err != nil {
			fmt.Printf("FAILED: %v\n", err)
		} else {
			fmt.Println("OK")
		}
	}

	fmt.Println("\nAll tests sent! Check http://localhost:8080")
}
