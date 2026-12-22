// Package store holds the achievements: titles and their per-network native ids, the catalogue
// consoles uploaded, each account's unlocks and the title history. One Postgres database
// (`achievements`); the schema migrates at start. Nothing console-shaped is stored: adapters map
// their ids to core accounts first.
package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var keyChars = regexp.MustCompile(`[^A-Za-z0-9:_-]`)

var (
	ErrNoTitle  = errors.New("achievements: unknown title")
	ErrBadGrade = errors.New("achievements: unknown grade")
	ErrConflict = errors.New("achievements: title mapping conflict")
)

// DefaultGroup is the base game's group id.
const DefaultGroup = "default"

type Store struct{ DB *pgxpool.Pool }

const schema = `
CREATE TABLE IF NOT EXISTS titles (
    key           TEXT PRIMARY KEY,
    name          TEXT NOT NULL DEFAULT '',
    cross_network BOOLEAN NOT NULL DEFAULT TRUE
);
CREATE TABLE IF NOT EXISTS title_keys (
    network   TEXT NOT NULL,
    native_id TEXT NOT NULL,
    title_key TEXT NOT NULL REFERENCES titles(key) ON UPDATE CASCADE,
    PRIMARY KEY (network, native_id)
);
CREATE INDEX IF NOT EXISTS title_keys_title ON title_keys (title_key);
CREATE TABLE IF NOT EXISTS groups (
    title_key   TEXT NOT NULL REFERENCES titles(key) ON UPDATE CASCADE,
    group_id    TEXT NOT NULL,
    name        TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    image       TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (title_key, group_id)
);
CREATE TABLE IF NOT EXISTS catalogue (
    title_key       TEXT NOT NULL REFERENCES titles(key) ON UPDATE CASCADE,
    achievement_id  TEXT NOT NULL,
    group_id        TEXT NOT NULL DEFAULT 'default',
    kind            TEXT NOT NULL DEFAULT 'achievement',
    name            TEXT NOT NULL DEFAULT '',
    description     TEXT NOT NULL DEFAULT '',
    grade           TEXT NOT NULL DEFAULT '',
    points          INTEGER NOT NULL DEFAULT 0,
    hidden          BOOLEAN NOT NULL DEFAULT FALSE,
    image           TEXT NOT NULL DEFAULT '',
    progress_target INTEGER NOT NULL DEFAULT 0,
    position        INTEGER NOT NULL DEFAULT 0,
    network         TEXT NOT NULL DEFAULT '',
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (title_key, achievement_id)
);
-- No foreign key to the catalogue: PS3 consoles unlock without ever uploading one.
CREATE TABLE IF NOT EXISTS unlock (
    account        UUID NOT NULL,
    title_key      TEXT NOT NULL REFERENCES titles(key) ON UPDATE CASCADE,
    achievement_id TEXT NOT NULL,
    unlocked_at    TIMESTAMPTZ,
    network        TEXT NOT NULL,
    progress       SMALLINT NOT NULL DEFAULT 0,
    grade          TEXT NOT NULL DEFAULT '',
    group_id       TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (account, title_key, achievement_id)
);
CREATE INDEX IF NOT EXISTS unlock_title ON unlock (title_key);
CREATE TABLE IF NOT EXISTS title_history (
    account     UUID NOT NULL,
    title_key   TEXT NOT NULL REFERENCES titles(key) ON UPDATE CASCADE,
    network     TEXT NOT NULL,
    first_seen  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_played TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (account, title_key, network)
);

INSERT INTO titles (key, name) VALUES
    ('terraria', 'Terraria'),
    ('minecraft', 'Minecraft'),
    ('minecraft-dungeons', 'Minecraft Dungeons'),
    ('minecraft-dungeons-2', 'Minecraft Dungeons II'),
    ('minecraft-legends', 'Minecraft Legends'),
    ('grounded', 'Grounded'),
    ('crash-team-racing-nitro-fueled', 'Crash Team Racing Nitro-Fueled'),
    ('astroneer', 'ASTRONEER')
ON CONFLICT DO NOTHING;
INSERT INTO title_keys (network, native_id, title_key) VALUES
    ('np', 'NPWR04270_00', 'terraria'),
    ('xbox', '2047319603', 'minecraft'),
    ('switch', '0100D71004694000', 'minecraft'),
    ('xbox', '1739375565', 'minecraft-dungeons'),
    ('xbox', '1739551181', 'minecraft-dungeons'),
    ('switch', '01006C100EC08000', 'minecraft-dungeons'),
    ('xbox', '1805509784', 'minecraft-dungeons-2'),
    ('switch', '0100A7C01B792000', 'minecraft-dungeons-2'),
    ('xbox', '1639060910', 'minecraft-legends'),
    ('switch', '01007C6012CC8000', 'minecraft-legends'),
    ('xbox', '2105342780', 'grounded'),
    ('switch', '01006F301AE9C000', 'grounded'),
    ('switch', '0100F9F00C696000', 'crash-team-racing-nitro-fueled'),
    ('switch', '0100E63013E60000', 'astroneer')
ON CONFLICT DO NOTHING;
`

// Open opens the pool and migrates.
func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{DB: pool}, nil
}

func (s *Store) Close() { s.DB.Close() }

// NormGrade maps the console spellings to one vocabulary: bronze, silver, gold, platinum or "".
func NormGrade(g string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(g)) {
	case "":
		return "", nil
	case "b", "bronze":
		return "bronze", nil
	case "s", "silver":
		return "silver", nil
	case "g", "gold":
		return "gold", nil
	case "p", "platinum":
		return "platinum", nil
	}
	return "", ErrBadGrade
}

// gradePoints is the neutral value of a grade when no catalogue row gives points (the PlayStation
// trophy values; Xbox achievements carry their gamerscore in the catalogue).
const gradePointsSQL = `(CASE %s WHEN 'bronze' THEN 15 WHEN 'silver' THEN 30 WHEN 'gold' THEN 90 WHEN 'platinum' THEN 180 ELSE 0 END)`

func gradePts(g string) int {
	switch g {
	case "bronze":
		return 15
	case "silver":
		return 30
	case "gold":
		return 90
	case "platinum":
		return 180
	}
	return 0
}

// ResolveTitle maps (network, native id) to the neutral title key. With create, an unmapped
// native id registers itself as title "<network>:<native>" so nothing is lost; the operator can
// MapTitle it before data exists. With an empty network, native is already a title key.
func (s *Store) ResolveTitle(ctx context.Context, network, native string, create bool) (string, error) {
	native = strings.TrimSpace(native)
	if native == "" {
		return "", ErrNoTitle
	}
	if network == "" {
		var k string
		err := s.DB.QueryRow(ctx, `SELECT key FROM titles WHERE key = $1`, native).Scan(&k)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNoTitle
		}
		return k, err
	}
	var k string
	err := s.DB.QueryRow(ctx, `SELECT title_key FROM title_keys WHERE network = $1 AND native_id = $2`, network, native).Scan(&k)
	if err == nil {
		return k, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if !create {
		return "", ErrNoTitle
	}
	key := network + ":" + keyChars.ReplaceAllString(native, "_")
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO titles (key, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, key, native); err != nil {
		return "", err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO title_keys (network, native_id, title_key) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, network, native, key); err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	// A concurrent MapTitle may have won.
	err = s.DB.QueryRow(ctx, `SELECT title_key FROM title_keys WHERE network = $1 AND native_id = $2`, network, native).Scan(&k)
	return k, err
}

// MapTitle creates the title if needed and maps (network, native) to it. A mapping that already
// points elsewhere is moved only when nothing has been stored under the old key.
func (s *Store) MapTitle(ctx context.Context, title, name, network, native string, cross *bool) error {
	if title == "" {
		return ErrNoTitle
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO titles (key, name) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE titles.name END`, title, name); err != nil {
		return err
	}
	if cross != nil {
		if _, err = tx.Exec(ctx, `UPDATE titles SET cross_network = $2 WHERE key = $1`, title, *cross); err != nil {
			return err
		}
	}
	if network != "" && native != "" {
		var old string
		err = tx.QueryRow(ctx, `SELECT title_key FROM title_keys WHERE network = $1 AND native_id = $2 FOR UPDATE`, network, native).Scan(&old)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			_, err = tx.Exec(ctx, `INSERT INTO title_keys (network, native_id, title_key) VALUES ($1, $2, $3)`, network, native, title)
		case err != nil:
		case old != title:
			var n int
			if err = tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM unlock WHERE title_key = $1) + (SELECT count(*) FROM catalogue WHERE title_key = $1)`, old).Scan(&n); err == nil {
				if n > 0 {
					return fmt.Errorf("%w: %s/%s already holds %d rows under %q", ErrConflict, network, native, n, old)
				}
				_, err = tx.Exec(ctx, `UPDATE title_keys SET title_key = $3 WHERE network = $1 AND native_id = $2`, network, native, title)
			}
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Group is a catalogue group (the base game or a DLC pack).
type Group struct{ ID, Name, Description, Image string }

// Item is one catalogue entry exactly as a console uploaded it.
type Item struct {
	ID, Group, Kind, Name, Description, Grade, Image string
	Points                                           *int
	Hidden                                           *bool
	ProgressTarget                                   *int
	Position                                         int
}

// UpsertCatalogue stores an upload. Text fields overwrite when non-empty, optional numbers and
// flags only when the upload set them; nothing is ever deleted.
func (s *Store) UpsertCatalogue(ctx context.Context, title, titleName, network string, groups []Group, items []Item) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if titleName != "" {
		if _, err = tx.Exec(ctx, `UPDATE titles SET name = $2 WHERE key = $1`, title, titleName); err != nil {
			return err
		}
	}
	for _, g := range groups {
		if _, err = tx.Exec(ctx, `INSERT INTO groups (title_key, group_id, name, description, image) VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (title_key, group_id) DO UPDATE SET
			  name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE groups.name END,
			  description = CASE WHEN EXCLUDED.description <> '' THEN EXCLUDED.description ELSE groups.description END,
			  image = CASE WHEN EXCLUDED.image <> '' THEN EXCLUDED.image ELSE groups.image END`,
			title, g.ID, g.Name, g.Description, g.Image); err != nil {
			return err
		}
	}
	for _, it := range items {
		grp := it.Group
		if grp == "" {
			grp = DefaultGroup
		}
		kind := it.Kind
		if kind == "" {
			kind = "achievement"
		}
		pts, hid, tgt := -1, -1, -1
		if it.Points != nil {
			pts = *it.Points
		}
		if it.Hidden != nil {
			hid = 0
			if *it.Hidden {
				hid = 1
			}
		}
		if it.ProgressTarget != nil {
			tgt = *it.ProgressTarget
		}
		// -1 = not uploaded: keep the stored value (or the column default on first insert).
		if _, err = tx.Exec(ctx, `INSERT INTO catalogue (title_key, achievement_id, group_id, kind, name, description, grade, points, hidden, image, progress_target, position, network)
			VALUES ($1,$2,$3,$4,$5,$6,$7,GREATEST($8,0),$9=1,$10,GREATEST($11,0),$12,$13)
			ON CONFLICT (title_key, achievement_id) DO UPDATE SET
			  group_id = EXCLUDED.group_id, kind = EXCLUDED.kind,
			  name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE catalogue.name END,
			  description = CASE WHEN EXCLUDED.description <> '' THEN EXCLUDED.description ELSE catalogue.description END,
			  grade = CASE WHEN EXCLUDED.grade <> '' THEN EXCLUDED.grade ELSE catalogue.grade END,
			  points = CASE WHEN $8 >= 0 THEN $8 ELSE catalogue.points END,
			  hidden = CASE WHEN $9 >= 0 THEN $9 = 1 ELSE catalogue.hidden END,
			  image = CASE WHEN EXCLUDED.image <> '' THEN EXCLUDED.image ELSE catalogue.image END,
			  progress_target = CASE WHEN $11 >= 0 THEN $11 ELSE catalogue.progress_target END,
			  position = CASE WHEN EXCLUDED.position <> 0 THEN EXCLUDED.position ELSE catalogue.position END,
			  network = EXCLUDED.network, updated_at = now()`,
			title, it.ID, grp, kind, it.Name, it.Description, it.Grade, pts, hid, it.Image, tgt, it.Position, network); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// TitleName returns the stored title name.
func (s *Store) TitleName(ctx context.Context, title string) (name string, cross bool, err error) {
	err = s.DB.QueryRow(ctx, `SELECT name, cross_network FROM titles WHERE key = $1`, title).Scan(&name, &cross)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", true, ErrNoTitle
	}
	return
}

// Catalogue returns a title's groups and items, ordered by position then id.
func (s *Store) Catalogue(ctx context.Context, title, group string) ([]Group, []Item, error) {
	var groups []Group
	rows, err := s.DB.Query(ctx, `SELECT group_id, name, description, image FROM groups WHERE title_key = $1 ORDER BY group_id <> 'default', group_id`, title)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name, &g.Description, &g.Image); err != nil {
			rows.Close()
			return nil, nil, err
		}
		groups = append(groups, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var items []Item
	rows, err = s.DB.Query(ctx, `SELECT achievement_id, group_id, kind, name, description, grade, points, hidden, image, progress_target, position
		FROM catalogue WHERE title_key = $1 AND ($2 = '' OR group_id = $2)
		ORDER BY position, length(achievement_id), achievement_id`, title, group)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var it Item
		var pts, tgt int
		var hid bool
		if err := rows.Scan(&it.ID, &it.Group, &it.Kind, &it.Name, &it.Description, &it.Grade, &pts, &hid, &it.Image, &tgt, &it.Position); err != nil {
			return nil, nil, err
		}
		it.Points, it.Hidden, it.ProgressTarget = &pts, &hid, &tgt
		items = append(items, it)
	}
	return groups, items, rows.Err()
}

// Mark is one unlock or progress record to store.
type Mark struct {
	ID       string
	Unlocked time.Time // zero = progress only
	Progress int
	Grade    string // normalised
	Group    string
}

// Stored is an unlock row as read back.
type Stored struct {
	ID       string
	Group    string
	Unlocked *time.Time
	Progress int
	Grade    string
	Network  string
	Newly    bool
}

// Unlock stores marks for one account in one title. The first recorded unlock time wins and never
// moves; progress only grows; a grade or group only fills in where empty. History is touched.
func (s *Store) Unlock(ctx context.Context, title, network, account string, marks []Mark, now time.Time) ([]Stored, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	out := make([]Stored, 0, len(marks))
	first, last := now, time.Time{}
	for _, m := range marks {
		var at *time.Time
		prog := m.Progress
		if !m.Unlocked.IsZero() {
			t := m.Unlocked
			at, prog = &t, 100
			if t.Before(first) {
				first = t
			}
			if t.After(last) {
				last = t
			}
		}
		var st Stored
		var prev *time.Time
		var existed bool
		err := tx.QueryRow(ctx, `WITH prev AS (SELECT unlocked_at FROM unlock WHERE account = $1 AND title_key = $2 AND achievement_id = $3),
			up AS (
			  INSERT INTO unlock (account, title_key, achievement_id, unlocked_at, network, progress, grade, group_id)
			  VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			  ON CONFLICT (account, title_key, achievement_id) DO UPDATE SET
			    unlocked_at = COALESCE(unlock.unlocked_at, EXCLUDED.unlocked_at),
			    progress = CASE WHEN COALESCE(unlock.unlocked_at, EXCLUDED.unlocked_at) IS NOT NULL THEN 100 ELSE GREATEST(unlock.progress, EXCLUDED.progress) END,
			    grade = CASE WHEN unlock.grade = '' THEN EXCLUDED.grade ELSE unlock.grade END,
			    group_id = CASE WHEN unlock.group_id = '' THEN EXCLUDED.group_id ELSE unlock.group_id END,
			    network = CASE WHEN unlock.unlocked_at IS NULL AND EXCLUDED.unlocked_at IS NOT NULL THEN EXCLUDED.network ELSE unlock.network END
			  RETURNING group_id, unlocked_at, progress, grade, network)
			SELECT COALESCE(c.group_id, NULLIF(up.group_id, ''), 'default'), up.unlocked_at, up.progress, COALESCE(NULLIF(c.grade, ''), up.grade), up.network,
			  EXISTS (SELECT 1 FROM prev), (SELECT unlocked_at FROM prev)
			FROM up LEFT JOIN catalogue c ON c.title_key = $2 AND c.achievement_id = $3`,
			account, title, m.ID, at, network, prog, m.Grade, m.Group).
			Scan(&st.Group, &st.Unlocked, &st.Progress, &st.Grade, &st.Network, &existed, &prev)
		if err != nil {
			return nil, err
		}
		st.ID = m.ID
		st.Newly = st.Unlocked != nil && (!existed || prev == nil)
		out = append(out, st)
	}
	if last.IsZero() || last.After(now) {
		last = now
	}
	if _, err := tx.Exec(ctx, `INSERT INTO title_history (account, title_key, network, first_seen, last_played) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (account, title_key, network) DO UPDATE SET
		  first_seen = LEAST(title_history.first_seen, EXCLUDED.first_seen),
		  last_played = GREATEST(title_history.last_played, EXCLUDED.last_played)`, account, title, network, first, last); err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}

// RecordTitle notes a play without an unlock.
func (s *Store) RecordTitle(ctx context.Context, title, network, account string, played time.Time) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO title_history (account, title_key, network, first_seen, last_played) VALUES ($1,$2,$3,$4,$4)
		ON CONFLICT (account, title_key, network) DO UPDATE SET
		  first_seen = LEAST(title_history.first_seen, EXCLUDED.first_seen),
		  last_played = GREATEST(title_history.last_played, EXCLUDED.last_played)`, account, title, network, played)
	return err
}

// TitleUnlocks is one title's rows for an account.
type TitleUnlocks struct {
	Title    string
	NativeID string
	Unlocks  []Stored
}

// Unlocks lists an account's rows. title empty + network set: every title mapped on that
// network. A title that opted out of cross-network shows only the caller network's rows.
func (s *Store) Unlocks(ctx context.Context, account, title, network, group string, withProgress bool) ([]TitleUnlocks, error) {
	rows, err := s.DB.Query(ctx, `SELECT u.title_key,
			COALESCE((SELECT min(k.native_id) FROM title_keys k WHERE k.title_key = u.title_key AND k.network = $2), ''),
			u.achievement_id, COALESCE(c.group_id, NULLIF(u.group_id, ''), 'default'), u.unlocked_at, u.progress,
			COALESCE(NULLIF(c.grade, ''), u.grade), u.network
		FROM unlock u JOIN titles t ON t.key = u.title_key
		LEFT JOIN catalogue c ON c.title_key = u.title_key AND c.achievement_id = u.achievement_id
		WHERE u.account = $1
		  AND ($3 = '' OR u.title_key = $3)
		  AND ($3 <> '' OR $2 = '' OR EXISTS (SELECT 1 FROM title_keys k WHERE k.title_key = u.title_key AND k.network = $2))
		  AND (t.cross_network OR $2 = '' OR u.network = $2)
		  AND ($4 OR u.unlocked_at IS NOT NULL)
		ORDER BY u.title_key, length(u.achievement_id), u.achievement_id`, account, network, title, withProgress)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TitleUnlocks
	for rows.Next() {
		var key, native string
		var st Stored
		if err := rows.Scan(&key, &native, &st.ID, &st.Group, &st.Unlocked, &st.Progress, &st.Grade, &st.Network); err != nil {
			return nil, err
		}
		if group != "" && st.Group != group {
			continue
		}
		if n := len(out); n == 0 || out[n-1].Title != key {
			out = append(out, TitleUnlocks{Title: key, NativeID: native})
		}
		out[len(out)-1].Unlocks = append(out[len(out)-1].Unlocks, st)
	}
	return out, rows.Err()
}

// GroupTotals is progress inside one group.
type GroupTotals struct {
	ID, Name                  string
	Total, Unlocked           int
	PointsTotal, PointsEarned int
	Percent                   int
}

// Progress is the totals of one title for one account.
type Progress struct {
	Title, Name                 string
	Total, Unlocked, InProgress int
	PointsTotal, PointsEarned   int
	Percent                     int
	Groups                      []GroupTotals
	Grades                      map[string]int
}

func pct(a, b int) int {
	if b <= 0 {
		return 0
	}
	return min(100, a*100/b)
}

// Progress totals a title for an account: the catalogue sets the totals, the account's rows the
// earned side; unlocks without a catalogue row still count (points from their grade).
func (s *Store) Progress(ctx context.Context, account, title, network string) (Progress, error) {
	p := Progress{Title: title, Grades: map[string]int{}}
	name, _, err := s.TitleName(ctx, title)
	if err != nil {
		return p, err
	}
	p.Name = name
	groups, items, err := s.Catalogue(ctx, title, "")
	if err != nil {
		return p, err
	}
	byGroup := map[string]*GroupTotals{}
	get := func(id string) *GroupTotals {
		g := byGroup[id]
		if g == nil {
			g = &GroupTotals{ID: id}
			byGroup[id] = g
		}
		return g
	}
	for _, g := range groups {
		get(g.ID).Name = g.Name
	}
	for _, it := range items {
		g := get(it.Group)
		g.Total++
		pts := 0
		if it.Points != nil {
			pts = *it.Points
		}
		if pts == 0 {
			gr, _ := NormGrade(it.Grade)
			pts = gradePts(gr)
		}
		g.PointsTotal += pts
	}
	tu, err := s.Unlocks(ctx, account, title, network, "", true)
	if err != nil {
		return p, err
	}
	pointsOf := map[string]int{}
	for _, it := range items {
		if it.Points != nil && *it.Points > 0 {
			pointsOf[it.ID] = *it.Points
		}
	}
	for _, t := range tu {
		for _, u := range t.Unlocks {
			if u.Unlocked == nil {
				p.InProgress++
				continue
			}
			g := get(u.Group)
			g.Unlocked++
			pts := pointsOf[u.ID]
			if pts == 0 {
				pts = gradePts(u.Grade)
			}
			g.PointsEarned += pts
			if u.Grade != "" {
				p.Grades[u.Grade]++
			}
		}
	}
	ids := make([]string, 0, len(byGroup))
	for id := range byGroup {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if (ids[i] == DefaultGroup) != (ids[j] == DefaultGroup) {
			return ids[i] == DefaultGroup
		}
		return ids[i] < ids[j]
	})
	for _, id := range ids {
		g := byGroup[id]
		g.Percent = pct(g.Unlocked, g.Total)
		p.Groups = append(p.Groups, *g)
		p.Total += g.Total
		p.Unlocked += g.Unlocked
		p.PointsTotal += g.PointsTotal
		p.PointsEarned += g.PointsEarned
	}
	p.Percent = pct(p.Unlocked, p.Total)
	return p, nil
}

// Summary is one row of an account's title list.
type Summary struct {
	Title, Name, NativeID     string
	FirstSeen, LastPlayed     time.Time
	Networks                  []string
	Unlocked, Total           int
	PointsEarned, PointsTotal int
}

// Titles lists the titles an account has history in, most recently played first.
func (s *Store) Titles(ctx context.Context, account, network string) ([]Summary, error) {
	rows, err := s.DB.Query(ctx, `SELECT h.title_key, t.name,
			COALESCE((SELECT min(k.native_id) FROM title_keys k WHERE k.title_key = h.title_key AND k.network = $2), ''),
			min(h.first_seen), max(h.last_played), array_agg(DISTINCT h.network ORDER BY h.network)
		FROM title_history h JOIN titles t ON t.key = h.title_key
		WHERE h.account = $1 AND (t.cross_network OR $2 = '' OR h.network = $2)
		GROUP BY h.title_key, t.name ORDER BY max(h.last_played) DESC, h.title_key`, account, network)
	if err != nil {
		return nil, err
	}
	var out []Summary
	keys := []string{}
	for rows.Next() {
		var sm Summary
		if err := rows.Scan(&sm.Title, &sm.Name, &sm.NativeID, &sm.FirstSeen, &sm.LastPlayed, &sm.Networks); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, sm)
		keys = append(keys, sm.Title)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	idx := map[string]*Summary{}
	for i := range out {
		idx[out[i].Title] = &out[i]
	}
	// Catalogue totals.
	rows, err = s.DB.Query(ctx, `SELECT title_key, count(*),
			COALESCE(sum(CASE WHEN points > 0 THEN points ELSE `+fmt.Sprintf(gradePointsSQL, "grade")+` END), 0)
		FROM catalogue WHERE title_key = ANY($1) GROUP BY title_key`, keys)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k string
		var n, pts int
		if err := rows.Scan(&k, &n, &pts); err != nil {
			rows.Close()
			return nil, err
		}
		idx[k].Total, idx[k].PointsTotal = n, pts
	}
	rows.Close()
	// Earned.
	rows, err = s.DB.Query(ctx, `SELECT u.title_key, count(*),
			COALESCE(sum(CASE WHEN c.points > 0 THEN c.points ELSE `+fmt.Sprintf(gradePointsSQL, "COALESCE(NULLIF(c.grade, ''), u.grade)")+` END), 0)
		FROM unlock u JOIN titles t ON t.key = u.title_key
		LEFT JOIN catalogue c ON c.title_key = u.title_key AND c.achievement_id = u.achievement_id
		WHERE u.account = $1 AND u.title_key = ANY($2) AND u.unlocked_at IS NOT NULL
		  AND (t.cross_network OR $3 = '' OR u.network = $3)
		GROUP BY u.title_key`, account, keys, network)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n, pts int
		if err := rows.Scan(&k, &n, &pts); err != nil {
			return nil, err
		}
		idx[k].Unlocked, idx[k].PointsEarned = n, pts
	}
	return out, rows.Err()
}

// Erase removes everything an account has (account erasure). Returns rows deleted.
func (s *Store) Erase(ctx context.Context, account string) (int64, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	a, err := tx.Exec(ctx, `DELETE FROM unlock WHERE account = $1`, account)
	if err != nil {
		return 0, err
	}
	b, err := tx.Exec(ctx, `DELETE FROM title_history WHERE account = $1`, account)
	if err != nil {
		return 0, err
	}
	return a.RowsAffected() + b.RowsAffected(), tx.Commit(ctx)
}
