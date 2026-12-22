// The achievements flow against a real Postgres (ACHIEVEMENTS_TEST_DATABASE_URL) and a fake
// account core over bufconn: catalogue upload, idempotent first-wins unlocks, progress, groups,
// title keys across networks, cross-network opt-out, history, events and the PS3 trophy shape.
// Skipped without a database, like every integration surface here.
package api_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"

	accountv1 "github.com/openpak/account-api/openpak/account/v1"
	"github.com/openpak/achievements/internal/api"
	"github.com/openpak/achievements/internal/core"
	"github.com/openpak/achievements/internal/grpcapi"
	"github.com/openpak/achievements/internal/service"
	"github.com/openpak/achievements/internal/store"
	pb "github.com/openpak/achievements/proto/openpak/achievements/v1"
)

const (
	alice = "11111111-1111-1111-1111-111111111111"
	bob   = "22222222-2222-2222-2222-222222222222"
	key   = "test-key-0123456789abcdef0123456789abcdef"
)

type fakeCore struct {
	accountv1.UnimplementedEventsServer
	announced []string
}

func (f *fakeCore) EmitEvent(_ context.Context, req *accountv1.EmitEventRequest) (*accountv1.EmitEventResponse, error) {
	f.announced = append(f.announced, req.GetType()+"|"+req.GetAccountId()+"|"+req.GetSubjectId())
	return &accountv1.EmitEventResponse{}, nil
}

type env struct {
	ac   pb.AchievementsClient
	fake *fakeCore
	http *httptest.Server
	ctx  context.Context
}

func setup(t *testing.T) *env {
	t.Helper()
	dbURL := os.Getenv("ACHIEVEMENTS_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("ACHIEVEMENTS_TEST_DATABASE_URL not set")
	}
	st, err := store.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if _, err := st.DB.Exec(context.Background(), `TRUNCATE unlock, title_history, catalogue, groups, title_keys, titles`); err != nil {
		t.Fatal(err)
	}
	if err := st.MapTitle(context.Background(), "terraria", "Terraria", "np", "NPWR04270_00", nil); err != nil {
		t.Fatal(err)
	}
	fake := &fakeCore{}
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	accountv1.RegisterEventsServer(gs, fake)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	dial := func(l *bufconn.Listener) *grpc.ClientConn {
		c, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return l.Dial() }))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	svc := &service.Service{Store: st, Core: core.New(accountv1.NewEventsClient(dial(lis)), key),
		Now: func() time.Time { return time.Unix(2_000_000_000, 0) }}
	lis2 := bufconn.Listen(1 << 20)
	gs2 := grpc.NewServer()
	pb.RegisterAchievementsServer(gs2, grpcapi.New(svc, key))
	go func() { _ = gs2.Serve(lis2) }()
	t.Cleanup(gs2.Stop)
	mux := http.NewServeMux()
	(&api.Server{Svc: svc, Key: key}).Register(mux)
	h := httptest.NewServer(mux)
	t.Cleanup(h.Close)
	return &env{ac: pb.NewAchievementsClient(dial(lis2)), fake: fake, http: h,
		ctx: metadata.AppendToOutgoingContext(context.Background(), "x-internal-key", key)}
}

func ref(network, title string) *pb.TitleRef { return &pb.TitleRef{Network: network, Title: title} }

func u(id string, at int64, grade string) *pb.UnlockItem {
	return &pb.UnlockItem{AchievementId: id, UnlockedUnix: at, Grade: grade}
}

func TestFlow(t *testing.T) {
	e := setup(t)

	// Auth.
	if _, err := e.ac.Unlock(context.Background(), &pb.UnlockRequest{Ref: ref("np", "NPWR04270_00"), Account: alice, Unlocks: []*pb.UnlockItem{u("0", 1, "")}}); err == nil {
		t.Fatal("call without key must fail")
	}

	// Unlock without a catalogue (PS3), then idempotency: the first time and grade stick.
	r, err := e.ac.Unlock(e.ctx, &pb.UnlockRequest{Ref: ref("np", "NPWR04270_00"), Account: alice,
		Unlocks: []*pb.UnlockItem{u("3", 300, "S"), u("0", 100, "")}})
	if err != nil || r.Title != "terraria" || !r.Results[0].NewlyUnlocked || r.Results[0].Grade != "silver" {
		t.Fatalf("first unlock: %v %+v", err, r)
	}
	r, err = e.ac.Unlock(e.ctx, &pb.UnlockRequest{Ref: ref("np", "NPWR04270_00"), Account: alice,
		Unlocks: []*pb.UnlockItem{u("0", 999, "G"), u("3", 1, "G")}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Results[0].NewlyUnlocked || r.Results[0].UnlockedUnix != 100 || r.Results[0].Grade != "gold" || r.Results[1].UnlockedUnix != 300 || r.Results[1].Grade != "silver" {
		t.Fatalf("first unlock must stick, grade only fills: %+v", r.Results)
	}
	if n := len(e.fake.announced); n != 2 {
		t.Fatalf("events: %v", e.fake.announced)
	}
	if e.fake.announced[0] != "achievement.unlocked|"+alice+"|terraria/3" {
		t.Fatalf("event shape: %v", e.fake.announced)
	}

	// Another account, unrelated.
	if lu, _ := e.ac.ListUnlocks(e.ctx, &pb.ListUnlocksRequest{Ref: ref("np", ""), Account: bob}); len(lu.Titles) != 0 {
		t.Fatalf("accounts must not share: %+v", lu)
	}
	lu, err := e.ac.ListUnlocks(e.ctx, &pb.ListUnlocksRequest{Ref: ref("np", ""), Account: alice})
	if err != nil || len(lu.Titles) != 1 || lu.Titles[0].NativeId != "NPWR04270_00" || len(lu.Titles[0].Unlocks) != 2 {
		t.Fatalf("list: %v %+v", err, lu)
	}

	// Catalogue as uploaded, with a DLC group, a hidden item and points.
	pts, hid := uint32(10), true
	_, err = e.ac.UpsertCatalogue(e.ctx, &pb.UpsertCatalogueRequest{Ref: ref("np", "NPWR04270_00"), TitleName: "Terraria",
		Groups: []*pb.Group{{Id: "default", Name: "Base"}, {Id: "001", Name: "Pack"}},
		Items: []*pb.Item{
			{Id: "0", Name: "Timber", Grade: "bronze"},
			{Id: "3", Name: "Hero", Grade: "S", Points: &pts},
			{Id: "5", Name: "Secret", Description: "shh", Grade: "gold", Hidden: &hid},
			{Id: "9", GroupId: "001", Name: "DLC boss", Grade: "platinum"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.ac.GetProgress(e.ctx, &pb.GetProgressRequest{Ref: ref("np", "NPWR04270_00"), Account: alice})
	if err != nil || p.Total != 4 || p.Unlocked != 2 || p.PointsEarned != 15+10 || p.PointsTotal != 15+10+90+180 || p.Percent != 50 || len(p.Groups) != 2 {
		t.Fatalf("progress: %v %+v", err, p)
	}
	if g := p.Groups[1]; g.GroupId != "001" || g.Total != 1 || g.Unlocked != 0 || g.Name != "Pack" {
		t.Fatalf("group: %+v", g)
	}
	// A re-upload that omits points/hidden keeps them; text only overwrites when set.
	if _, err = e.ac.UpsertCatalogue(e.ctx, &pb.UpsertCatalogueRequest{Ref: ref("np", "NPWR04270_00"), Items: []*pb.Item{{Id: "3", Name: ""}}}); err != nil {
		t.Fatal(err)
	}
	cat, _ := e.ac.GetCatalogue(e.ctx, &pb.GetCatalogueRequest{Ref: ref("np", "NPWR04270_00")})
	var item3, item5 *pb.Item
	for _, it := range cat.Items {
		switch it.Id {
		case "3":
			item3 = it
		case "5":
			item5 = it
		}
	}
	if item3.GetName() != "Hero" || item3.GetPoints() != 10 || item3.Grade != "silver" || item5.Name != "" || item5.Description != "" {
		t.Fatalf("catalogue: %+v %+v", item3, item5)
	}
	cat, _ = e.ac.GetCatalogue(e.ctx, &pb.GetCatalogueRequest{Ref: ref("np", "NPWR04270_00"), IncludeHidden: true})
	if cat.Title != "terraria" || cat.TitleName != "Terraria" || len(cat.Items) != 4 {
		t.Fatalf("catalogue full: %+v", cat)
	}

	// Progress trophy: partial progress, then the unlock.
	if _, err = e.ac.Unlock(e.ctx, &pb.UnlockRequest{Ref: ref("np", "NPWR04270_00"), Account: alice, Unlocks: []*pb.UnlockItem{{AchievementId: "9", Progress: 40}}}); err != nil {
		t.Fatal(err)
	}
	p, _ = e.ac.GetProgress(e.ctx, &pb.GetProgressRequest{Ref: ref("np", "NPWR04270_00"), Account: alice})
	if p.InProgress != 1 || p.Unlocked != 2 {
		t.Fatalf("in progress: %+v", p)
	}
	r, _ = e.ac.Unlock(e.ctx, &pb.UnlockRequest{Ref: ref("np", "NPWR04270_00"), Account: alice, Unlocks: []*pb.UnlockItem{{AchievementId: "9", Progress: 20}, u("9", 900, "")}[1:]})
	if !r.Results[0].NewlyUnlocked || r.Results[0].Progress != 100 || r.Results[0].GroupId != "001" {
		t.Fatalf("progress to unlock: %+v", r.Results[0])
	}
	p, _ = e.ac.GetProgress(e.ctx, &pb.GetProgressRequest{Ref: ref("np", "NPWR04270_00"), Account: alice})
	if p.Groups[1].Unlocked != 1 || p.Groups[1].PointsEarned != 180 || p.Grades["platinum"] != 1 {
		t.Fatalf("dlc group: %+v", p)
	}

	// Cross-network: a PS4 id mapped to the same title shares one history; Xbox gets its own key.
	if _, err = e.ac.MapTitle(e.ctx, &pb.MapTitleRequest{Title: "terraria", Network: "np", NativeId: "NPWR22222_00"}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.ac.Unlock(e.ctx, &pb.UnlockRequest{Ref: ref("np", "NPWR22222_00"), Account: alice, Unlocks: []*pb.UnlockItem{u("0", 5000, "")}}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.ac.Unlock(e.ctx, &pb.UnlockRequest{Ref: ref("x360", "4D5307E6"), Account: alice, Unlocks: []*pb.UnlockItem{u("1", 700, "")}}); err != nil {
		t.Fatal(err)
	}
	lu, _ = e.ac.ListUnlocks(e.ctx, &pb.ListUnlocksRequest{Ref: ref("np", "NPWR22222_00"), Account: alice})
	if len(lu.Titles) != 1 || len(lu.Titles[0].Unlocks) != 3 || lu.Titles[0].NativeId != "NPWR04270_00" {
		t.Fatalf("one history across np ids: %+v", lu)
	}
	if _, err = e.ac.RecordTitle(e.ctx, &pb.RecordTitleRequest{Ref: ref("x360", "FFFE07D1"), Account: alice, TitleName: "Halo", PlayedUnix: 1234}); err != nil {
		t.Fatal(err)
	}
	ts, err := e.ac.ListTitles(e.ctx, &pb.ListTitlesRequest{Account: alice})
	if err != nil || len(ts.Titles) != 3 {
		t.Fatalf("titles: %v %+v", err, ts)
	}
	if tt := ts.Titles[0]; tt.Title != "terraria" || tt.Unlocked != 3 || len(tt.Networks) != 1 {
		t.Fatalf("terraria summary: %+v", tt)
	}
	// Most recent first: terraria (5000), Halo (1234), the x360 unlock at 700.
	if last := ts.Titles[1]; last.TitleName != "Halo" || last.LastPlayedUnix != 1234 {
		t.Fatalf("recordtitle: %+v", last)
	}

	// Opt-out: terraria becomes private to the network that wrote; x360 sees none of np's rows.
	f := false
	if _, err = e.ac.MapTitle(e.ctx, &pb.MapTitleRequest{Title: "terraria", CrossNetwork: &f}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.ac.MapTitle(e.ctx, &pb.MapTitleRequest{Title: "terraria", Network: "x360", NativeId: "4D5307E6"}); err == nil {
		t.Fatal("moving a mapping that holds rows must fail")
	}
	ts, _ = e.ac.ListTitles(e.ctx, &pb.ListTitlesRequest{Account: alice, Network: "x360"})
	for _, tt := range ts.Titles {
		if tt.Title == "terraria" {
			t.Fatalf("private title leaked: %+v", tt)
		}
	}

	// HTTP: PS3 trophy shape and auth.
	get := func(path, hdr, val string) (int, map[string]any) {
		req, _ := http.NewRequest("GET", e.http.URL+path, nil)
		if hdr != "" {
			req.Header.Set(hdr, val)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	path := "/internal/accounts/" + alice + "/achievement-collection"
	if c, _ := get(path, "", ""); c != 401 {
		t.Fatal("collection needs the internal key")
	}
	if _, err = e.ac.Unlock(e.ctx, &pb.UnlockRequest{Ref: ref("np", "NPWR04270_00"), Account: alice, Unlocks: []*pb.UnlockItem{{AchievementId: "5", Progress: 12}}}); err != nil {
		t.Fatal(err)
	}
	// Cross-network title_ids include every mapped network's native_id when cross_network is true.
	if _, err = e.ac.MapTitle(e.ctx, &pb.MapTitleRequest{Title: "minecraft", Name: "Minecraft", Network: "xbox", NativeId: "2047319603"}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.ac.MapTitle(e.ctx, &pb.MapTitleRequest{Title: "minecraft", Name: "Minecraft", Network: "switch", NativeId: "0100D71004694000"}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.ac.Unlock(e.ctx, &pb.UnlockRequest{Ref: ref("xbox", "2047319603"), Account: alice, Unlocks: []*pb.UnlockItem{u("1", 600, "")}}); err != nil {
		t.Fatal(err)
	}
	code, collection := get(path, "X-Internal-Key", key)
	data, _ := json.Marshal(collection)
	if code != 200 || !strings.Contains(string(data), "Hero") || !strings.Contains(string(data), `"progress":12`) || strings.Contains(string(data), "Secret") || strings.Contains(string(data), "shh") || !strings.Contains(string(data), "0100D71004694000") || !strings.Contains(string(data), "2047319603") {
		t.Fatalf("collection: %d %s", code, data)
	}
	if c, _ := get("/v1/users/"+alice+"/trophies", "", ""); c != 401 {
		t.Fatalf("trophies without key: %d", c)
	}
	if c, _ := get("/v1/users/"+alice+"/trophies", "Authorization", "Bearer nope"); c != 401 {
		t.Fatalf("trophies bad key: %d", c)
	}
	if c, _ := get("/v1/users/"+alice+"/trophies", "Authorization", "Bearer"+key); c != 401 {
		t.Fatalf("trophies malformed: %d", c)
	}
	c, m := get("/v1/users/"+alice+"/trophies", "Authorization", "Bearer "+key)
	if c != 200 {
		t.Fatalf("trophies: %d", c)
	}
	games := m["games"].([]any)
	if len(games) != 1 {
		t.Fatalf("games: %+v", m)
	}
	g := games[0].(map[string]any)
	if g["communication_id"] != "NPWR04270_00" || len(g["trophies"].([]any)) != 3 {
		t.Fatalf("game: %+v", g)
	}
	first := g["trophies"].([]any)[0].(map[string]any)
	if first["id"].(float64) != 0 || first["earned_at"].(float64) != 100 || first["grade"] != "B" { // the uploaded catalogue grade beats the console hint
		t.Fatalf("trophy: %+v", first)
	}
	if c, _ := get("/v1/users/"+bob+"/trophies", "Authorization", "Bearer "+key); c != 200 {
		t.Fatal("empty account must be 200")
	}
	_, m = get("/v1/users/"+bob+"/trophies", "Authorization", "Bearer "+key)
	if gs, ok := m["games"].([]any); !ok || len(gs) != 0 {
		t.Fatalf("empty games must be [] not null: %+v", m)
	}
	if c, _ := get("/v1/users/not-a-uuid/trophies", "Authorization", "Bearer "+key); c != 400 {
		t.Fatal("bad account must be 400")
	}
	if c, m := get("/internal/accounts/"+alice+"/achievements?network=x360", "X-Internal-Key", key); c != 200 || len(m["titles"].([]any)) == 0 {
		t.Fatalf("neutral list: %d %+v", c, m)
	}
	if c, _ := get("/internal/accounts/"+alice+"/achievements", "", ""); c != 401 {
		t.Fatal("neutral list needs the key")
	}

	// Erasure.
	req, _ := http.NewRequest("DELETE", e.http.URL+"/internal/accounts/"+alice+"/achievements", nil)
	req.Header.Set("X-Internal-Key", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("erase: %v %v", err, resp)
	}
	if ts, _ = e.ac.ListTitles(e.ctx, &pb.ListTitlesRequest{Account: alice}); len(ts.Titles) != 0 {
		t.Fatalf("erased account still has titles: %+v", ts)
	}

	// Validation.
	for _, bad := range []*pb.UnlockRequest{
		{Ref: ref("np", "X"), Account: "nope", Unlocks: []*pb.UnlockItem{u("1", 1, "")}},
		{Ref: ref("np", "X"), Account: alice, Unlocks: []*pb.UnlockItem{u("1", 1, "Z")}},
		{Ref: ref("np", "X"), Account: alice, Unlocks: []*pb.UnlockItem{u("1", 1, ""), u("1", 2, "")}},
		{Ref: ref("np", "X"), Account: alice},
		{Ref: ref("", "X"), Account: alice, Unlocks: []*pb.UnlockItem{u("1", 1, "")}},
	} {
		if _, err := e.ac.Unlock(e.ctx, bad); err == nil {
			t.Errorf("accepted %s", bad.String())
		}
	}
}
