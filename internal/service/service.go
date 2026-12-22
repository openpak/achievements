// Package service is the achievements' rules on top of the store: title resolution, input
// limits and the announcements a new unlock produces. The gRPC and HTTP surfaces are thin maps
// onto it.
package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"time"

	emit "github.com/openpak/rewards-emit"

	"github.com/openpak/achievements/internal/store"
)

const (
	MaxItems  = 4096
	MaxString = 1024
)

var (
	ErrBadAccount = errors.New("achievements: account ids are UUIDs")
	ErrBadRequest = errors.New("achievements: bad request")
	ErrTooLarge   = errors.New("achievements: too many items or value too large")
)

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Announcer is the account core as this service uses it.
type Announcer interface {
	Announce(ctx context.Context, account, subject string) error
}

type Service struct {
	Store   *store.Store
	Core    Announcer
	Rewards *emit.Client // nil or disabled: no rewards events
	Now     func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Ref names a title as a caller sees it.
type Ref struct{ Network, Title string }

func validAccount(a string) error {
	if !uuidRE.MatchString(a) {
		return ErrBadAccount
	}
	return nil
}

func tooLong(ss ...string) bool {
	for _, s := range ss {
		if len(s) > MaxString {
			return true
		}
	}
	return false
}

// UpsertCatalogue stores an upload; the title registers itself when unknown.
func (s *Service) UpsertCatalogue(ctx context.Context, r Ref, titleName string, groups []store.Group, items []store.Item) (string, error) {
	if r.Network == "" || len(items)+len(groups) > MaxItems {
		return "", ErrBadRequest
	}
	title, err := s.Store.ResolveTitle(ctx, r.Network, r.Title, true)
	if err != nil {
		return "", err
	}
	for i := range groups {
		if groups[i].ID == "" {
			groups[i].ID = store.DefaultGroup
		}
		if tooLong(groups[i].ID, groups[i].Name, groups[i].Description, groups[i].Image) {
			return "", ErrTooLarge
		}
	}
	for i := range items {
		it := &items[i]
		if it.ID == "" {
			return "", ErrBadRequest
		}
		if tooLong(it.ID, it.Group, it.Kind, it.Name, it.Description, it.Image) {
			return "", ErrTooLarge
		}
		if it.Kind != "" && it.Kind != "achievement" && it.Kind != "avatar_award" {
			return "", fmt.Errorf("%w: kind %q", ErrBadRequest, it.Kind)
		}
		if it.Grade, err = store.NormGrade(it.Grade); err != nil {
			return "", err
		}
	}
	return title, s.Store.UpsertCatalogue(ctx, title, titleName, r.Network, groups, items)
}

// Catalogue reads a title's catalogue. Hidden items lose their text unless includeHidden.
func (s *Service) Catalogue(ctx context.Context, r Ref, group string, includeHidden bool) (string, string, []store.Group, []store.Item, error) {
	title, err := s.Store.ResolveTitle(ctx, r.Network, r.Title, false)
	if err != nil {
		return "", "", nil, nil, err
	}
	name, _, err := s.Store.TitleName(ctx, title)
	if err != nil {
		return "", "", nil, nil, err
	}
	gs, items, err := s.Store.Catalogue(ctx, title, group)
	if err != nil {
		return "", "", nil, nil, err
	}
	if !includeHidden {
		for i := range items {
			if items[i].Hidden != nil && *items[i].Hidden {
				items[i].Name, items[i].Description, items[i].Image = "", "", ""
			}
		}
	}
	return title, name, gs, items, nil
}

// Mark is one requested unlock or progress record.
type Mark struct {
	ID           string
	UnlockedUnix int64
	Progress     int
	Grade        string
	Group        string
}

// Unlock stores marks for an account and announces each newly stored unlock.
func (s *Service) Unlock(ctx context.Context, r Ref, account string, marks []Mark) (string, []store.Stored, error) {
	if err := validAccount(account); err != nil {
		return "", nil, err
	}
	if r.Network == "" || len(marks) == 0 {
		return "", nil, ErrBadRequest
	}
	if len(marks) > MaxItems {
		return "", nil, ErrTooLarge
	}
	ms := make([]store.Mark, 0, len(marks))
	seen := map[string]bool{}
	for _, m := range marks {
		if m.ID == "" || tooLong(m.ID, m.Group) || m.UnlockedUnix < 0 || m.UnlockedUnix > 4102444800 || m.Progress < 0 || m.Progress > 100 {
			return "", nil, ErrBadRequest
		}
		if seen[m.ID] {
			return "", nil, fmt.Errorf("%w: duplicate achievement %q", ErrBadRequest, m.ID)
		}
		seen[m.ID] = true
		g, err := store.NormGrade(m.Grade)
		if err != nil {
			return "", nil, err
		}
		sm := store.Mark{ID: m.ID, Progress: m.Progress, Grade: g, Group: m.Group}
		if m.UnlockedUnix > 0 {
			sm.Unlocked = time.Unix(m.UnlockedUnix, 0).UTC()
		}
		ms = append(ms, sm)
	}
	title, err := s.Store.ResolveTitle(ctx, r.Network, r.Title, true)
	if err != nil {
		return "", nil, err
	}
	res, err := s.Store.Unlock(ctx, title, r.Network, account, ms, s.now())
	if err != nil {
		return "", nil, err
	}
	for _, st := range res {
		if st.Newly {
			s.announce(ctx, title, account, st)
		}
	}
	return title, res, nil
}

// announce tells the account core and rewards about a newly stored unlock. A failure is logged
// and never fails the unlock: the row is the truth, the events are best effort.
func (s *Service) announce(ctx context.Context, title, account string, st store.Stored) {
	if s.Core != nil {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if err := s.Core.Announce(cctx, account, title+"/"+st.ID); err != nil {
			log.Printf("achievements: announce %s/%s: %v", title, st.ID, err)
		}
		cancel()
	}
	if s.Rewards.Enabled() {
		s.Rewards.Event(emit.Event{
			ID:      fmt.Sprintf("ach:%s:%s:%s", title, st.ID, account),
			Metric:  "achievement_unlocked." + title,
			Account: account,
			At:      *st.Unlocked,
		})
	}
}

// Unlocks lists an account's rows.
func (s *Service) Unlocks(ctx context.Context, r Ref, account, group string, withProgress bool) ([]store.TitleUnlocks, error) {
	if err := validAccount(account); err != nil {
		return nil, err
	}
	title := ""
	if r.Title != "" {
		t, err := s.Store.ResolveTitle(ctx, r.Network, r.Title, false)
		if errors.Is(err, store.ErrNoTitle) {
			return nil, nil // a title nobody has written to
		}
		if err != nil {
			return nil, err
		}
		title = t
	} else if r.Network == "" {
		return nil, ErrBadRequest
	}
	return s.Store.Unlocks(ctx, account, title, r.Network, group, withProgress)
}

// Progress totals a title for an account.
func (s *Service) Progress(ctx context.Context, r Ref, account string) (store.Progress, error) {
	if err := validAccount(account); err != nil {
		return store.Progress{}, err
	}
	title, err := s.Store.ResolveTitle(ctx, r.Network, r.Title, false)
	if err != nil {
		return store.Progress{}, err
	}
	return s.Store.Progress(ctx, account, title, r.Network)
}

// Titles lists an account's title history.
func (s *Service) Titles(ctx context.Context, account, network string) ([]store.Summary, error) {
	if err := validAccount(account); err != nil {
		return nil, err
	}
	return s.Store.Titles(ctx, account, network)
}

// RecordTitle notes a play without an unlock.
func (s *Service) RecordTitle(ctx context.Context, r Ref, account, titleName string, playedUnix int64) (string, error) {
	if err := validAccount(account); err != nil {
		return "", err
	}
	if r.Network == "" || playedUnix < 0 || playedUnix > 4102444800 {
		return "", ErrBadRequest
	}
	title, err := s.Store.ResolveTitle(ctx, r.Network, r.Title, true)
	if err != nil {
		return "", err
	}
	if titleName != "" {
		if err := s.Store.MapTitle(ctx, title, titleName, "", "", nil); err != nil {
			return "", err
		}
	}
	at := s.now().UTC()
	if playedUnix > 0 && time.Unix(playedUnix, 0).Before(at) {
		at = time.Unix(playedUnix, 0).UTC()
	}
	return title, s.Store.RecordTitle(ctx, title, r.Network, account, at)
}

func (s *Service) Collection(ctx context.Context, account string) ([]store.CollectionGame, error) {
	if err := validAccount(account); err != nil {
		return nil, err
	}
	return s.Store.Collection(ctx, account)
}
