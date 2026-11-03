// Achievements: the neutral achievements store. Titles carry one key on every network; a
// catalogue as the consoles uploaded it; unlocks and progress by account; a title history.
// Console adapters (np-trophy, x360-xstats/progress, ps5-trophy, xbl) call it over gRPC.
// Ports: 20220 HTTP, 20221 gRPC, 20222 metrics (docs ports.md, block 20220).
package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	emit "github.com/openpak/rewards-emit"
	"google.golang.org/grpc"

	"github.com/openpak/achievements/internal/api"
	"github.com/openpak/achievements/internal/core"
	"github.com/openpak/achievements/internal/grpcapi"
	"github.com/openpak/achievements/internal/grpclog"
	"github.com/openpak/achievements/internal/httplog"
	"github.com/openpak/achievements/internal/service"
	"github.com/openpak/achievements/internal/store"
	pb "github.com/openpak/achievements/proto/openpak/achievements/v1"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	ctx := context.Background()
	st, err := store.Open(ctx, env("ACHIEVEMENTS_DATABASE_URL", "postgres://postgres:test@127.0.0.1:54329/achievements?sslmode=disable"))
	if err != nil {
		log.Fatalf("achievements: database: %v", err)
	}
	defer st.Close()
	rw := emit.FromEnv("achievements") // off unless REWARDS_EVENTS_URL and the key are set
	defer rw.Close(ctx)
	svc := &service.Service{Store: st, Rewards: rw}
	// The account core's event stream admits a closed set of types; "achievement.unlocked" is not
	// in it yet, so the announcement stays off until the core knows the type.
	if os.Getenv("ACHIEVEMENTS_ANNOUNCE") == "1" {
		coreClient, err := core.Dial(env("ACHIEVEMENTS_CORE_ADDRESS", "127.0.0.1:20001"), os.Getenv("ACHIEVEMENTS_CORE_INTERNAL_KEY"))
		if err != nil {
			log.Fatalf("achievements: %v", err)
		}
		svc.Core = coreClient
		log.Print("achievements: announcing unlocks on the account core's event stream")
	}
	key := os.Getenv("ACHIEVEMENTS_INTERNAL_KEY")
	if len(key) < 32 {
		log.Fatal("achievements: ACHIEVEMENTS_INTERNAL_KEY (>= 32 bytes) must be set")
	}

	mux := http.NewServeMux()
	(&api.Server{Svc: svc, Key: key}).Register(mux)
	httpAddr := env("ACHIEVEMENTS_HTTP_ADDR", "127.0.0.1:20220")
	go func() {
		log.Printf("achievements: http on %s", httpAddr)
		srv := &http.Server{Addr: httpAddr, Handler: httplog.Middleware(mux), ReadHeaderTimeout: 5 * time.Second}
		log.Fatal(srv.ListenAndServe())
	}()

	grpcAddr := env("ACHIEVEMENTS_GRPC_ADDR", "127.0.0.1:20221")
	lis, err := net.Listen("tcp", grpcAddr)
	if err != nil {
		log.Fatalf("achievements: grpc listen: %v", err)
	}
	gs := grpc.NewServer(grpc.ChainUnaryInterceptor(grpclog.Unary), grpc.MaxRecvMsgSize(8<<20))
	pb.RegisterAchievementsServer(gs, grpcapi.New(svc, key))
	go func() {
		log.Printf("achievements: grpc on %s", grpcAddr)
		log.Fatal(gs.Serve(lis))
	}()

	// Metrics: none beyond the process yet; the port stays claimed so the block is 20220..20229.
	metricsAddr := env("ACHIEVEMENTS_METRICS_ADDR", "127.0.0.1:20222")
	go func() {
		m := http.NewServeMux()
		m.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
		log.Fatal(http.ListenAndServe(metricsAddr, m))
	}()

	select {}
}
