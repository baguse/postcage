package mailparser

import "testing"

func TestParseDecodedSubject(t *testing.T) {
	raw := []byte("From: test@example.com\r\n" +
		"To: baguse@localhost\r\n" +
		"Subject: =?utf-8?q?Test_6_-_Quoted_Printable_Encoding?=\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"Content-Transfer-Encoding: quoted-printable\r\n" +
		"\r\n" +
		"Hello =E2=80=99s caf=C3=A9=2C r=C3=A9sum=C3=A9.")

	parsed, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	want := "Test 6 - Quoted Printable Encoding"
	if parsed.Subject != want {
		t.Fatalf("Subject = %q, want %q", parsed.Subject, want)
	}
}
