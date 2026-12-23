package imap

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/postcage/internal/models"
	"github.com/postcage/internal/store"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"golang.org/x/crypto/bcrypt"
)

type memStore struct {
	mu        sync.Mutex
	users     map[string]*models.User
	mailboxes map[string]*models.Mailbox
	emails    map[string]*models.Email
	nextUID   uint32
	nextID    int
}

func newMemStore() *memStore {
	return &memStore{
		users:     make(map[string]*models.User),
		mailboxes: make(map[string]*models.Mailbox),
		emails:    make(map[string]*models.Email),
	}
}

func (m *memStore) genID(prefix string) string {
	m.nextID++
	return fmt.Sprintf("%s-%d", prefix, m.nextID)
}

func (m *memStore) GetUserByUsername(_ context.Context, username string) (*models.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.users[username], nil
}

func (m *memStore) GetMailboxByName(_ context.Context, userID, name string) (*models.Mailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mb := range m.mailboxes {
		if mb.UserID == userID && mb.Name == name {
			return mb, nil
		}
	}
	return nil, nil
}

func (m *memStore) FindOrCreateMailbox(_ context.Context, userID, name string) (*models.Mailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mb := range m.mailboxes {
		if mb.UserID == userID && mb.Name == name {
			return mb, nil
		}
	}
	mb := &models.Mailbox{
		ID:        m.genID("mb"),
		UserID:    userID,
		Name:      name,
		CreatedAt: time.Now(),
	}
	m.mailboxes[mb.ID] = mb
	return mb, nil
}

func (m *memStore) GetMailboxesByUser(_ context.Context, userID string) ([]models.Mailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []models.Mailbox
	for _, mb := range m.mailboxes {
		if mb.UserID == userID {
			out = append(out, *mb)
		}
	}
	return out, nil
}

func (m *memStore) GetEmailsByMailboxWithRaw(_ context.Context, mailboxID string) ([]models.Email, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []models.Email
	for _, e := range m.emails {
		if e.MailboxID == mailboxID {
			out = append(out, *e)
		}
	}
	// Sort by UID ascending
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].UID < out[i].UID {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out, nil
}

func (m *memStore) GetMailboxStats(_ context.Context, mailboxID string) (*store.MailboxStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := &store.MailboxStats{UIDNext: 1}
	for _, e := range m.emails {
		if e.MailboxID != mailboxID {
			continue
		}
		st.NumMessages++
		st.TotalSize += int64(len(e.RawEmail))
		if e.UID >= st.UIDNext {
			st.UIDNext = e.UID + 1
		}
		if !hasFlag(e.Flags, imap.FlagSeen) {
			st.NumUnseen++
		}
	}
	return st, nil
}

func (m *memStore) DeleteMailbox(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.mailboxes, id)
	for eid, e := range m.emails {
		if e.MailboxID == id {
			delete(m.emails, eid)
		}
	}
	return nil
}

func (m *memStore) RenameMailbox(_ context.Context, userID, oldName, newName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mb := range m.mailboxes {
		if mb.UserID == userID && mb.Name == oldName {
			mb.Name = newName
		}
	}
	return nil
}

func (m *memStore) CreateEmail(_ context.Context, email *models.Email) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextUID++
	if email.ID == "" {
		email.ID = m.genID("email")
	}
	email.UID = m.nextUID
	if email.ReceivedAt.IsZero() {
		email.ReceivedAt = time.Now()
	}
	cp := *email
	m.emails[cp.ID] = &cp
	return nil
}

func (m *memStore) DeleteEmail(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.emails, id)
	return nil
}

func (m *memStore) UpdateEmailFlags(_ context.Context, emailID string, flags []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.emails[emailID]; ok {
		e.Flags = append([]string(nil), flags...)
	}
	return nil
}

func (m *memStore) CopyEmailToMailbox(_ context.Context, emailID, targetMailboxID string) (uint32, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	orig, ok := m.emails[emailID]
	if !ok {
		return 0, fmt.Errorf("email not found")
	}
	m.nextUID++
	cp := *orig
	cp.ID = m.genID("email")
	cp.MailboxID = targetMailboxID
	cp.UID = m.nextUID
	m.emails[cp.ID] = &cp
	return cp.UID, nil
}

func startTestIMAPServer(t *testing.T, st Store) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	srv := NewServer(st)
	go func() {
		_ = srv.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return ln.Addr().String()
}

func TestIMAPEndToEnd(t *testing.T) {
	st := newMemStore()
	hash, err := bcrypt.GenerateFromPassword([]byte("secret123"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	st.users["alice"] = &models.User{
		ID:           "user-1",
		Username:     "alice",
		PasswordHash: string(hash),
	}
	mb, _ := st.FindOrCreateMailbox(context.Background(), "user-1", "inbox")
	rawMsg := "From: sender@example.com\r\nTo: alice@localhost\r\nSubject: Hello IMAP\r\nDate: Mon, 09 Dec 2026 12:00:00 +0000\r\n\r\nHello from IMAP test!"
	_ = st.CreateEmail(context.Background(), &models.Email{
		MailboxID: mb.ID,
		FromAddr:  "sender@example.com",
		Subject:   "Hello IMAP",
		RawEmail:  []byte(rawMsg),
	})

	addr := startTestIMAPServer(t, st)
	c, err := imapclient.DialInsecure(addr, nil)
	if err != nil {
		t.Fatalf("DialInsecure: %v", err)
	}
	defer c.Close()

	// 1. Invalid login fails
	if err := c.Login("alice", "wrong").Wait(); err == nil {
		t.Fatal("expected login with wrong password to fail")
	}

	// 2. Valid login succeeds (also works with full email-style username like alice@sandbox.local)
	if err := c.Login("alice@sandbox.local", "secret123").Wait(); err != nil {
		t.Fatalf("Login: %v", err)
	}

	// 3. List mailboxes -> INBOX
	listData, err := c.List("", "*", nil).Collect()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listData) != 1 || listData[0].Mailbox != "INBOX" {
		t.Fatalf("List = %+v, want 1 mailbox named INBOX", listData)
	}
	inboxOnly, err := c.List("", "INBOX", nil).Collect()
	if err != nil || len(inboxOnly) != 1 || inboxOnly[0].Mailbox != "INBOX" {
		t.Fatalf("List INBOX = %+v, err=%v", inboxOnly, err)
	}

	// 3b. Status INBOX
	statusData, err := c.Status("INBOX", &imap.StatusOptions{
		NumMessages: true,
		UIDNext:     true,
		UIDValidity: true,
		NumUnseen:   true,
		NumDeleted:  true,
		Size:        true,
	}).Wait()
	if err != nil {
		t.Fatalf("Status INBOX: %v", err)
	}
	if statusData.NumMessages == nil || *statusData.NumMessages != 1 {
		t.Fatalf("Status NumMessages = %v, want 1", statusData.NumMessages)
	}

	// 3c. Verify raw STATUS with RECENT (as sent by Mailspring) does not panic
	rawConn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("net.Dial: %v", err)
	}
	defer rawConn.Close()
	_, _ = rawConn.Write([]byte("A1 LOGIN alice secret123\r\nA2 STATUS INBOX (MESSAGES RECENT UIDNEXT UIDVALIDITY UNSEEN)\r\nA3 LOGOUT\r\n"))
	buf := make([]byte, 4096)
	n, _ := rawConn.Read(buf)
	resp := string(buf[:n])
	for !strings.Contains(resp, "A2 OK") {
		m, readErr := rawConn.Read(buf)
		if m > 0 {
			resp += string(buf[:m])
		}
		if readErr != nil {
			break
		}
	}
	if !strings.Contains(resp, "RECENT 0") || !strings.Contains(resp, "A2 OK") {
		t.Fatalf("raw STATUS response = %q, want RECENT 0 and A2 OK", resp)
	}

	// 4. Select INBOX
	sel, err := c.Select("INBOX", nil).Wait()
	if err != nil {
		t.Fatalf("Select INBOX: %v", err)
	}
	if sel.NumMessages != 1 {
		t.Fatalf("NumMessages = %d, want 1", sel.NumMessages)
	}

	// 5. Fetch message envelope, UID, and body
	var seqSet imap.SeqSet
	seqSet.AddNum(1)
	msgs, err := c.Fetch(seqSet, &imap.FetchOptions{
		UID:         true,
		Envelope:    true,
		RFC822Size:  true,
		BodySection: []*imap.FetchItemBodySection{{}},
	}).Collect()
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("Fetch returned %d messages, want 1", len(msgs))
	}
	if msgs[0].Envelope == nil || msgs[0].Envelope.Subject != "Hello IMAP" {
		t.Fatalf("Envelope = %+v, want Subject 'Hello IMAP'", msgs[0].Envelope)
	}
	var bodyGot string
	for _, b := range msgs[0].BodySection {
		bodyGot = string(b.Bytes)
	}
	if !strings.Contains(bodyGot, "Hello from IMAP test!") {
		t.Fatalf("Body = %q, want to contain 'Hello from IMAP test!'", bodyGot)
	}

	// 6. Search by Subject
	searchData, err := c.Search(&imap.SearchCriteria{
		Header: []imap.SearchCriteriaHeaderField{{Key: "Subject", Value: "Hello IMAP"}},
	}, nil).Wait()
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(searchData.AllSeqNums()) != 1 || searchData.AllSeqNums()[0] != 1 {
		t.Fatalf("Search SeqNums = %v, want [1]", searchData.AllSeqNums())
	}

	// 6b. Mark \Seen and verify Status NumUnseen drops to 0 and Fetch returns \Seen
	if err := c.Store(seqSet, &imap.StoreFlags{
		Op:    imap.StoreFlagsAdd,
		Flags: []imap.Flag{imap.FlagSeen},
	}, nil).Close(); err != nil {
		t.Fatalf("Store Seen: %v", err)
	}
	afterSeen, err := c.Status("INBOX", &imap.StatusOptions{NumUnseen: true}).Wait()
	if err != nil {
		t.Fatalf("Status after Seen: %v", err)
	}
	if afterSeen.NumUnseen == nil || *afterSeen.NumUnseen != 0 {
		t.Fatalf("NumUnseen after Seen = %v, want 0", afterSeen.NumUnseen)
	}

	// 7. Create Archive mailbox, Copy message, and verify it's in Archive
	if err := c.Create("Archive", nil).Wait(); err != nil {
		t.Fatalf("Create Archive: %v", err)
	}
	if _, err := c.Copy(seqSet, "Archive").Wait(); err != nil {
		t.Fatalf("Copy to Archive: %v", err)
	}
	archSel, err := c.Select("Archive", nil).Wait()
	if err != nil {
		t.Fatalf("Select Archive: %v", err)
	}
	if archSel.NumMessages != 1 {
		t.Fatalf("Archive NumMessages = %d, want 1", archSel.NumMessages)
	}

	// 8. Mark \Deleted and Expunge
	if err := c.Store(seqSet, &imap.StoreFlags{
		Op:    imap.StoreFlagsAdd,
		Flags: []imap.Flag{imap.FlagDeleted},
	}, nil).Close(); err != nil {
		t.Fatalf("Store: %v", err)
	}
	expunged, err := c.Expunge().Collect()
	if err != nil {
		t.Fatalf("Expunge: %v", err)
	}
	if len(expunged) != 1 || expunged[0] != 1 {
		t.Fatalf("Expunge = %v, want [1]", expunged)
	}

	// 9. Rename and Delete Archive
	if err := c.Unselect().Wait(); err != nil {
		t.Fatalf("Unselect: %v", err)
	}
	if err := c.Rename("Archive", "OldArchive", nil).Wait(); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := c.Delete("OldArchive").Wait(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if err := c.Logout().Wait(); err != nil {
		t.Fatalf("Logout: %v", err)
	}
}
