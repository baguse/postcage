package imap

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net/mail"
	"strings"
	"time"

	"github.com/postcage/internal/mailparser"
	"github.com/postcage/internal/models"
	"github.com/postcage/internal/store"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-message/textproto"
	"golang.org/x/crypto/bcrypt"
)

type Store interface {
	GetUserByUsername(ctx context.Context, username string) (*models.User, error)
	GetMailboxByName(ctx context.Context, userID, name string) (*models.Mailbox, error)
	FindOrCreateMailbox(ctx context.Context, userID, name string) (*models.Mailbox, error)
	GetMailboxesByUser(ctx context.Context, userID string) ([]models.Mailbox, error)
	GetEmailsByMailboxWithRaw(ctx context.Context, mailboxID string) ([]models.Email, error)
	GetMailboxStats(ctx context.Context, mailboxID string) (*store.MailboxStats, error)
	DeleteMailbox(ctx context.Context, id string) error
	RenameMailbox(ctx context.Context, userID, oldName, newName string) error
	CreateEmail(ctx context.Context, email *models.Email) error
	DeleteEmail(ctx context.Context, id string) error
	UpdateEmailFlags(ctx context.Context, emailID string, flags []string) error
	CopyEmailToMailbox(ctx context.Context, emailID, targetMailboxID string) (uint32, error)
}

var _ Store = (store.Store)(nil)

func NewServer(s Store, tlsConfigs ...*tls.Config) *imapserver.Server {
	var tlsCfg *tls.Config
	if len(tlsConfigs) > 0 {
		tlsCfg = tlsConfigs[0]
	}
	return imapserver.New(&imapserver.Options{
		NewSession: func(conn *imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return &Session{
				store:       s,
				deletedUIDs: make(map[imap.UID]bool),
			}, nil, nil
		},
		Caps: imap.CapSet{
			imap.CapIMAP4rev1: {},
			imap.CapIdle:      {},
		},
		TLSConfig:    tlsCfg,
		InsecureAuth: true,
	})
}

type Session struct {
	store           Store
	user            *models.User
	selectedMailbox *models.Mailbox
	emails          []models.Email
	deletedUIDs     map[imap.UID]bool
}

var _ imapserver.Session = (*Session)(nil)

func (s *Session) Close() error {
	return nil
}

func (s *Session) Login(username, password string) error {
	ctx := context.Background()
	user, err := s.store.GetUserByUsername(ctx, username)
	if (err != nil || user == nil) && strings.Contains(username, "@") {
		localPart := strings.SplitN(username, "@", 2)[0]
		user, err = s.store.GetUserByUsername(ctx, localPart)
	}
	if err != nil || user == nil {
		return imapserver.ErrAuthFailed
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return imapserver.ErrAuthFailed
	}
	s.user = user
	log.Printf("IMAP Login: %s (user_id=%s)", user.Username, user.ID)
	return nil
}

func (s *Session) resolveMailbox(ctx context.Context, name string) (*models.Mailbox, error) {
	if s.user == nil {
		return nil, fmt.Errorf("not authenticated")
	}
	if strings.EqualFold(name, "INBOX") {
		if m, err := s.store.GetMailboxByName(ctx, s.user.ID, "inbox"); err == nil && m != nil {
			return m, nil
		}
		if m, err := s.store.GetMailboxByName(ctx, s.user.ID, "default"); err == nil && m != nil {
			return m, nil
		}
		return s.store.FindOrCreateMailbox(ctx, s.user.ID, "inbox")
	}
	return s.store.GetMailboxByName(ctx, s.user.ID, name)
}

func displayMailboxName(name string) string {
	if strings.EqualFold(name, "inbox") {
		return "INBOX"
	}
	return name
}

func (s *Session) List(w *imapserver.ListWriter, ref string, patterns []string, options *imap.ListOptions) error {
	if s.user == nil {
		return fmt.Errorf("not authenticated")
	}
	if len(patterns) == 1 && patterns[0] == "" {
		return w.WriteList(&imap.ListData{
			Attrs: []imap.MailboxAttr{imap.MailboxAttrNoSelect},
			Delim: '/',
		})
	}

	ctx := context.Background()
	if _, err := s.store.FindOrCreateMailbox(ctx, s.user.ID, "inbox"); err != nil {
		return err
	}
	mailboxes, err := s.store.GetMailboxesByUser(ctx, s.user.ID)
	if err != nil {
		return err
	}

	if len(patterns) == 0 {
		patterns = []string{"*"}
	}

	for _, m := range mailboxes {
		name := displayMailboxName(m.Name)
		matched := false
		for _, p := range patterns {
			if imapserver.MatchList(name, '/', ref, p) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}

		data := &imap.ListData{
			Delim:   '/',
			Mailbox: name,
		}
		if name == "INBOX" {
			data.Attrs = []imap.MailboxAttr{imap.MailboxAttrHasNoChildren}
		}
		if err := w.WriteList(data); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) Status(mailbox string, options *imap.StatusOptions) (*imap.StatusData, error) {
	ctx := context.Background()
	m, err := s.resolveMailbox(ctx, mailbox)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeNonExistent, Text: "mailbox does not exist"}
	}

	stats, err := s.store.GetMailboxStats(ctx, m.ID)
	if err != nil {
		return nil, err
	}

	numMessages := stats.NumMessages
	uidNext := imap.UID(stats.UIDNext)
	totalSize := stats.TotalSize
	numUnseen := stats.NumUnseen
	var numRecent uint32
	var numDeleted uint32
	var deletedStorage int64

	return &imap.StatusData{
		Mailbox:        displayMailboxName(m.Name),
		NumMessages:    &numMessages,
		NumRecent:      &numRecent,
		UIDNext:        uidNext,
		UIDValidity:    1,
		NumUnseen:      &numUnseen,
		NumDeleted:     &numDeleted,
		Size:           &totalSize,
		DeletedStorage: &deletedStorage,
	}, nil
}

func (s *Session) Select(mailbox string, options *imap.SelectOptions) (*imap.SelectData, error) {
	ctx := context.Background()
	m, err := s.resolveMailbox(ctx, mailbox)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeNonExistent, Text: "mailbox does not exist"}
	}

	emails, err := s.store.GetEmailsByMailboxWithRaw(ctx, m.ID)
	if err != nil {
		return nil, err
	}

	s.selectedMailbox = m
	s.emails = emails
	s.deletedUIDs = make(map[imap.UID]bool)

	var uidNext imap.UID = 1
	for _, e := range emails {
		if imap.UID(e.UID) >= uidNext {
			uidNext = imap.UID(e.UID) + 1
		}
	}

	return &imap.SelectData{
		Flags:          []imap.Flag{imap.FlagSeen, imap.FlagAnswered, imap.FlagFlagged, imap.FlagDeleted, imap.FlagDraft},
		PermanentFlags: []imap.Flag{imap.FlagSeen, imap.FlagAnswered, imap.FlagFlagged, imap.FlagDeleted, imap.FlagDraft},
		NumMessages:    uint32(len(emails)),
		UIDNext:        uidNext,
		UIDValidity:    1,
		ReadOnly:       options != nil && options.ReadOnly,
	}, nil
}

func (s *Session) Unselect() error {
	s.selectedMailbox = nil
	s.emails = nil
	s.deletedUIDs = make(map[imap.UID]bool)
	return nil
}

func (s *Session) Create(mailbox string, options *imap.CreateOptions) error {
	if s.user == nil {
		return fmt.Errorf("not authenticated")
	}
	name := strings.TrimSpace(mailbox)
	if strings.EqualFold(name, "INBOX") {
		name = "inbox"
	}
	_, err := s.store.FindOrCreateMailbox(context.Background(), s.user.ID, name)
	return err
}

func (s *Session) Delete(mailbox string) error {
	if s.user == nil {
		return fmt.Errorf("not authenticated")
	}
	if strings.EqualFold(mailbox, "INBOX") {
		return &imap.Error{Type: imap.StatusResponseTypeNo, Text: "cannot delete INBOX"}
	}
	ctx := context.Background()
	m, err := s.store.GetMailboxByName(ctx, s.user.ID, mailbox)
	if err != nil || m == nil {
		return &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeNonExistent, Text: "mailbox does not exist"}
	}
	return s.store.DeleteMailbox(ctx, m.ID)
}

func (s *Session) Rename(mailbox, newName string, options *imap.RenameOptions) error {
	if s.user == nil {
		return fmt.Errorf("not authenticated")
	}
	if strings.EqualFold(mailbox, "INBOX") || strings.EqualFold(newName, "INBOX") {
		return &imap.Error{Type: imap.StatusResponseTypeNo, Text: "cannot rename INBOX"}
	}
	return s.store.RenameMailbox(context.Background(), s.user.ID, mailbox, newName)
}

func (s *Session) Subscribe(mailbox string) error   { return nil }
func (s *Session) Unsubscribe(mailbox string) error { return nil }

func (s *Session) Append(mailbox string, r imap.LiteralReader, options *imap.AppendOptions) (*imap.AppendData, error) {
	ctx := context.Background()
	m, err := s.resolveMailbox(ctx, mailbox)
	if err != nil {
		return nil, err
	}
	if m == nil {
		name := mailbox
		if strings.EqualFold(name, "INBOX") {
			name = "inbox"
		}
		m, err = s.store.FindOrCreateMailbox(ctx, s.user.ID, name)
		if err != nil {
			return nil, err
		}
	}

	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}

	parsed, err := mailparser.Parse(raw)
	if err != nil {
		parsed = &mailparser.ParsedEmail{Raw: raw}
	}

	var toAddrs, ccAddrs []mail.Address
	for _, to := range parsed.To {
		if addrs, err := mail.ParseAddressList(to); err == nil {
			for _, a := range addrs {
				toAddrs = append(toAddrs, *a)
			}
		}
	}
	for _, cc := range parsed.CC {
		if addrs, err := mail.ParseAddressList(cc); err == nil {
			for _, a := range addrs {
				ccAddrs = append(ccAddrs, *a)
			}
		}
	}

	email := &models.Email{
		MailboxID: m.ID,
		FromAddr:  parsed.From,
		ToAddrs:   toAddrs,
		CCAddrs:   ccAddrs,
		Subject:   parsed.Subject,
		RawEmail:  raw,
		HTMLBody:  parsed.HTMLBody,
		TextBody:  parsed.TextBody,
	}
	if err := s.store.CreateEmail(ctx, email); err != nil {
		return nil, err
	}

	emails, err := s.store.GetEmailsByMailboxWithRaw(ctx, m.ID)
	var uid imap.UID = 1
	if err == nil && len(emails) > 0 {
		uid = imap.UID(emails[len(emails)-1].UID)
	}
	return &imap.AppendData{
		UID:         uid,
		UIDValidity: 1,
	}, nil
}

func (s *Session) Poll(w *imapserver.UpdateWriter, allowExpunge bool) error {
	if s.selectedMailbox == nil {
		return nil
	}
	stats, err := s.store.GetMailboxStats(context.Background(), s.selectedMailbox.ID)
	if err != nil {
		return err
	}
	if int(stats.NumMessages) != len(s.emails) {
		emails, err := s.store.GetEmailsByMailboxWithRaw(context.Background(), s.selectedMailbox.ID)
		if err != nil {
			return err
		}
		s.emails = emails
		return w.WriteNumMessages(stats.NumMessages)
	}
	return nil
}

func (s *Session) Idle(w *imapserver.UpdateWriter, stop <-chan struct{}) error {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return nil
		case <-ticker.C:
			if err := s.Poll(w, true); err != nil {
				return err
			}
		}
	}
}

func (s *Session) matchNumSet(numSet imap.NumSet, seqNum uint32, uid imap.UID) bool {
	switch set := numSet.(type) {
	case imap.SeqSet:
		return set.Contains(seqNum)
	case imap.UIDSet:
		return set.Contains(uid)
	default:
		return false
	}
}

func (s *Session) Search(kind imapserver.NumKind, criteria *imap.SearchCriteria, options *imap.SearchOptions) (*imap.SearchData, error) {
	if s.selectedMailbox == nil {
		return nil, fmt.Errorf("no mailbox selected")
	}

	var seqSet imap.SeqSet
	var uidSet imap.UIDSet
	for i, e := range s.emails {
		seqNum := uint32(i + 1)
		uid := imap.UID(e.UID)

		if !matchCriteria(criteria, seqNum, uid, e) {
			continue
		}
		seqSet.AddNum(seqNum)
		uidSet.AddNum(uid)
	}

	if kind == imapserver.NumKindUID {
		return &imap.SearchData{All: uidSet}, nil
	}
	return &imap.SearchData{All: seqSet}, nil
}

func matchCriteria(c *imap.SearchCriteria, seqNum uint32, uid imap.UID, e models.Email) bool {
	if c == nil {
		return true
	}
	for _, s := range c.SeqNum {
		if !s.Contains(seqNum) {
			return false
		}
	}
	for _, u := range c.UID {
		if !u.Contains(uid) {
			return false
		}
	}
	for _, h := range c.Header {
		val := ""
		switch strings.ToLower(h.Key) {
		case "subject":
			val = e.Subject
		case "from":
			val = e.FromAddr
		default:
			val = string(e.RawEmail)
		}
		if !strings.Contains(strings.ToLower(val), strings.ToLower(h.Value)) {
			return false
		}
	}
	for _, txt := range c.Text {
		if !strings.Contains(strings.ToLower(string(e.RawEmail)), strings.ToLower(txt)) {
			return false
		}
	}
	for _, body := range c.Body {
		if !strings.Contains(strings.ToLower(string(e.RawEmail)), strings.ToLower(body)) {
			return false
		}
	}
	return true
}

func (s *Session) Fetch(w *imapserver.FetchWriter, numSet imap.NumSet, options *imap.FetchOptions) error {
	if s.selectedMailbox == nil {
		return fmt.Errorf("no mailbox selected")
	}

	// Refresh emails if empty or to stay current
	if emails, err := s.store.GetEmailsByMailboxWithRaw(context.Background(), s.selectedMailbox.ID); err == nil {
		s.emails = emails
	}

	for i, e := range s.emails {
		seqNum := uint32(i + 1)
		uid := imap.UID(e.UID)
		if !s.matchNumSet(numSet, seqNum, uid) {
			continue
		}

		markSeen := false
		for _, section := range options.BodySection {
			if !section.Peek {
				markSeen = true
				break
			}
		}
		if markSeen && !hasFlag(e.Flags, imap.FlagSeen) {
			s.emails[i].Flags = append(s.emails[i].Flags, string(imap.FlagSeen))
			e.Flags = s.emails[i].Flags
			_ = s.store.UpdateEmailFlags(context.Background(), e.ID, e.Flags)
		}

		fw := w.CreateMessage(seqNum)
		if options.UID {
			fw.WriteUID(uid)
		}
		if options.Flags || markSeen {
			fw.WriteFlags(toIMAPFlags(e.Flags, s.deletedUIDs[uid]))
		}
		if options.InternalDate {
			fw.WriteInternalDate(e.ReceivedAt)
		}
		if options.RFC822Size {
			fw.WriteRFC822Size(int64(len(e.RawEmail)))
		}
		if options.Envelope {
			h, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(e.RawEmail)))
			if err == nil {
				fw.WriteEnvelope(imapserver.ExtractEnvelope(h))
			}
		}
		if options.BodyStructure != nil {
			bs := imapserver.ExtractBodyStructure(bytes.NewReader(e.RawEmail))
			fw.WriteBodyStructure(bs)
		}
		for _, section := range options.BodySection {
			buf := imapserver.ExtractBodySection(bytes.NewReader(e.RawEmail), section)
			wc := fw.WriteBodySection(section, int64(len(buf)))
			if _, err := wc.Write(buf); err != nil {
				return err
			}
			if err := wc.Close(); err != nil {
				return err
			}
		}
		for _, section := range options.BinarySection {
			buf := imapserver.ExtractBinarySection(bytes.NewReader(e.RawEmail), section)
			wc := fw.WriteBinarySection(section, int64(len(buf)))
			if _, err := wc.Write(buf); err != nil {
				return err
			}
			if err := wc.Close(); err != nil {
				return err
			}
		}
		for _, section := range options.BinarySectionSize {
			size := imapserver.ExtractBinarySectionSize(bytes.NewReader(e.RawEmail), section)
			fw.WriteBinarySectionSize(section, size)
		}
		if err := fw.Close(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) Store(w *imapserver.FetchWriter, numSet imap.NumSet, flags *imap.StoreFlags, options *imap.StoreOptions) error {
	if s.selectedMailbox == nil {
		return fmt.Errorf("no mailbox selected")
	}

	ctx := context.Background()
	hasDeleted := false
	for _, f := range flags.Flags {
		if f == imap.FlagDeleted {
			hasDeleted = true
			break
		}
	}

	for i, e := range s.emails {
		seqNum := uint32(i + 1)
		uid := imap.UID(e.UID)
		if !s.matchNumSet(numSet, seqNum, uid) {
			continue
		}

		switch flags.Op {
		case imap.StoreFlagsSet:
			s.deletedUIDs[uid] = hasDeleted
		case imap.StoreFlagsAdd:
			if hasDeleted {
				s.deletedUIDs[uid] = true
			}
		case imap.StoreFlagsDel:
			if hasDeleted {
				delete(s.deletedUIDs, uid)
			}
		}

		updated := applyStoreFlags(e.Flags, flags.Op, flags.Flags)
		s.emails[i].Flags = updated
		if err := s.store.UpdateEmailFlags(ctx, e.ID, updated); err != nil {
			return err
		}

		if !flags.Silent {
			fw := w.CreateMessage(seqNum)
			fw.WriteFlags(toIMAPFlags(updated, s.deletedUIDs[uid]))
			if err := fw.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasFlag(flags []string, target imap.Flag) bool {
	for _, f := range flags {
		if strings.EqualFold(f, string(target)) {
			return true
		}
	}
	return false
}

func toIMAPFlags(flags []string, deleted bool) []imap.Flag {
	var out []imap.Flag
	for _, f := range flags {
		out = append(out, imap.Flag(f))
	}
	if deleted && !hasFlag(flags, imap.FlagDeleted) {
		out = append(out, imap.FlagDeleted)
	}
	return out
}

func applyStoreFlags(existing []string, op imap.StoreFlagsOp, incoming []imap.Flag) []string {
	var nonDeleted []imap.Flag
	for _, f := range incoming {
		if f != imap.FlagDeleted {
			nonDeleted = append(nonDeleted, f)
		}
	}

	switch op {
	case imap.StoreFlagsSet:
		var out []string
		for _, f := range nonDeleted {
			out = append(out, string(f))
		}
		return out
	case imap.StoreFlagsAdd:
		out := append([]string(nil), existing...)
		for _, f := range nonDeleted {
			if !hasFlag(out, f) {
				out = append(out, string(f))
			}
		}
		return out
	case imap.StoreFlagsDel:
		var out []string
		for _, cur := range existing {
			remove := false
			for _, f := range nonDeleted {
				if strings.EqualFold(cur, string(f)) {
					remove = true
					break
				}
			}
			if !remove {
				out = append(out, cur)
			}
		}
		return out
	default:
		return existing
	}
}

func (s *Session) Expunge(w *imapserver.ExpungeWriter, uids *imap.UIDSet) error {
	if s.selectedMailbox == nil {
		return fmt.Errorf("no mailbox selected")
	}
	ctx := context.Background()
	var remaining []models.Email
	offset := 0
	for i, e := range s.emails {
		uid := imap.UID(e.UID)
		shouldDelete := s.deletedUIDs[uid] && (uids == nil || uids.Contains(uid))
		if shouldDelete {
			if err := s.store.DeleteEmail(ctx, e.ID); err != nil {
				return err
			}
			delete(s.deletedUIDs, uid)
			seqNum := uint32(i + 1 - offset)
			if err := w.WriteExpunge(seqNum); err != nil {
				return err
			}
			offset++
		} else {
			remaining = append(remaining, e)
		}
	}
	s.emails = remaining
	return nil
}

func (s *Session) Copy(numSet imap.NumSet, dest string) (*imap.CopyData, error) {
	if s.selectedMailbox == nil {
		return nil, fmt.Errorf("no mailbox selected")
	}
	ctx := context.Background()
	target, err := s.resolveMailbox(ctx, dest)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeTryCreate, Text: "destination mailbox does not exist"}
	}

	var srcUIDs, dstUIDs imap.UIDSet
	for i, e := range s.emails {
		seqNum := uint32(i + 1)
		uid := imap.UID(e.UID)
		if !s.matchNumSet(numSet, seqNum, uid) {
			continue
		}
		newUID, err := s.store.CopyEmailToMailbox(ctx, e.ID, target.ID)
		if err != nil {
			return nil, err
		}
		srcUIDs.AddNum(uid)
		dstUIDs.AddNum(imap.UID(newUID))
	}

	return &imap.CopyData{
		UIDValidity: 1,
		SourceUIDs:  srcUIDs,
		DestUIDs:    dstUIDs,
	}, nil
}
