// Package grpcapi is the achievements' gRPC surface for the console-side adapters (np-trophy,
// x360-xstats, x360-progress, ps5-trophy, xbl): the same rules as the HTTP surface, one wire.
package grpcapi

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/openpak/achievements/internal/service"
	"github.com/openpak/achievements/internal/store"
	pb "github.com/openpak/achievements/proto/openpak/achievements/v1"
)

type Server struct {
	pb.UnimplementedAchievementsServer
	svc *service.Service
	key string
}

func New(svc *service.Service, internalKey string) *Server {
	return &Server{svc: svc, key: internalKey}
}

func (s *Server) authorize(ctx context.Context) error {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok || s.key == "" {
		return status.Error(codes.Unauthenticated, "missing internal credentials")
	}
	if vals := md.Get("x-internal-key"); len(vals) == 0 || vals[0] != s.key {
		return status.Error(codes.Unauthenticated, "missing internal credentials")
	}
	return nil
}

func ref(r *pb.TitleRef) service.Ref {
	return service.Ref{Network: r.GetNetwork(), Title: r.GetTitle()}
}

func unix(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

func pbStored(st store.Stored) *pb.Unlocked {
	return &pb.Unlocked{AchievementId: st.ID, GroupId: st.Group, UnlockedUnix: unix(st.Unlocked), Progress: uint32(st.Progress),
		Grade: st.Grade, Network: st.Network, NewlyUnlocked: st.Newly}
}

func (s *Server) UpsertCatalogue(ctx context.Context, req *pb.UpsertCatalogueRequest) (*pb.UpsertCatalogueResponse, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	var groups []store.Group
	for _, g := range req.GetGroups() {
		groups = append(groups, store.Group{ID: g.GetId(), Name: g.GetName(), Description: g.GetDescription(), Image: g.GetImage()})
	}
	var items []store.Item
	for _, it := range req.GetItems() {
		si := store.Item{ID: it.GetId(), Group: it.GetGroupId(), Kind: it.GetKind(), Name: it.GetName(), Description: it.GetDescription(),
			Grade: it.GetGrade(), Image: it.GetImage(), Position: int(it.GetPosition())}
		if it.Points != nil {
			v := int(it.GetPoints())
			si.Points = &v
		}
		if it.Hidden != nil {
			v := it.GetHidden()
			si.Hidden = &v
		}
		if it.ProgressTarget != nil {
			v := int(it.GetProgressTarget())
			si.ProgressTarget = &v
		}
		items = append(items, si)
	}
	title, err := s.svc.UpsertCatalogue(ctx, ref(req.GetRef()), req.GetTitleName(), groups, items)
	if err != nil {
		return nil, mapErr(err)
	}
	return &pb.UpsertCatalogueResponse{Title: title, Items: uint32(len(items))}, nil
}

func (s *Server) GetCatalogue(ctx context.Context, req *pb.GetCatalogueRequest) (*pb.GetCatalogueResponse, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	title, name, gs, items, err := s.svc.Catalogue(ctx, ref(req.GetRef()), req.GetGroupId(), req.GetIncludeHidden())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &pb.GetCatalogueResponse{Title: title, TitleName: name}
	for _, g := range gs {
		out.Groups = append(out.Groups, &pb.Group{Id: g.ID, Name: g.Name, Description: g.Description, Image: g.Image})
	}
	for _, it := range items {
		pi := &pb.Item{Id: it.ID, GroupId: it.Group, Kind: it.Kind, Name: it.Name, Description: it.Description, Grade: it.Grade, Image: it.Image, Position: uint32(it.Position)}
		if it.Points != nil {
			v := uint32(*it.Points)
			pi.Points = &v
		}
		if it.Hidden != nil {
			pi.Hidden = it.Hidden
		}
		if it.ProgressTarget != nil {
			v := uint32(*it.ProgressTarget)
			pi.ProgressTarget = &v
		}
		out.Items = append(out.Items, pi)
	}
	return out, nil
}

func (s *Server) Unlock(ctx context.Context, req *pb.UnlockRequest) (*pb.UnlockResponse, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	marks := make([]service.Mark, 0, len(req.GetUnlocks()))
	for _, u := range req.GetUnlocks() {
		marks = append(marks, service.Mark{ID: u.GetAchievementId(), UnlockedUnix: u.GetUnlockedUnix(), Progress: int(min(u.GetProgress(), 1000)),
			Grade: u.GetGrade(), Group: u.GetGroupId()})
	}
	title, res, err := s.svc.Unlock(ctx, ref(req.GetRef()), req.GetAccount(), marks)
	if err != nil {
		return nil, mapErr(err)
	}
	out := &pb.UnlockResponse{Title: title}
	for _, st := range res {
		out.Results = append(out.Results, pbStored(st))
	}
	return out, nil
}

func (s *Server) ListUnlocks(ctx context.Context, req *pb.ListUnlocksRequest) (*pb.ListUnlocksResponse, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	tus, err := s.svc.Unlocks(ctx, ref(req.GetRef()), req.GetAccount(), req.GetGroupId(), req.GetIncludeProgress())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &pb.ListUnlocksResponse{}
	for _, t := range tus {
		pt := &pb.TitleUnlocks{Title: t.Title, NativeId: t.NativeID}
		for _, u := range t.Unlocks {
			pt.Unlocks = append(pt.Unlocks, pbStored(u))
		}
		out.Titles = append(out.Titles, pt)
	}
	return out, nil
}

func (s *Server) GetProgress(ctx context.Context, req *pb.GetProgressRequest) (*pb.GetProgressResponse, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	p, err := s.svc.Progress(ctx, ref(req.GetRef()), req.GetAccount())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &pb.GetProgressResponse{Title: p.Title, TitleName: p.Name, Total: uint32(p.Total), Unlocked: uint32(p.Unlocked),
		PointsTotal: uint32(p.PointsTotal), PointsEarned: uint32(p.PointsEarned), Percent: uint32(p.Percent),
		InProgress: uint32(p.InProgress), Grades: map[string]uint32{}}
	for g, n := range p.Grades {
		out.Grades[g] = uint32(n)
	}
	for _, g := range p.Groups {
		out.Groups = append(out.Groups, &pb.GroupProgress{GroupId: g.ID, Name: g.Name, Total: uint32(g.Total), Unlocked: uint32(g.Unlocked),
			PointsTotal: uint32(g.PointsTotal), PointsEarned: uint32(g.PointsEarned), Percent: uint32(g.Percent)})
	}
	return out, nil
}

func (s *Server) ListTitles(ctx context.Context, req *pb.ListTitlesRequest) (*pb.ListTitlesResponse, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	sms, err := s.svc.Titles(ctx, req.GetAccount(), req.GetNetwork())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &pb.ListTitlesResponse{}
	for _, m := range sms {
		out.Titles = append(out.Titles, &pb.TitleSummary{Title: m.Title, TitleName: m.Name, NativeId: m.NativeID,
			FirstSeenUnix: m.FirstSeen.Unix(), LastPlayedUnix: m.LastPlayed.Unix(), Networks: m.Networks,
			Unlocked: uint32(m.Unlocked), Total: uint32(m.Total), PointsEarned: uint32(m.PointsEarned), PointsTotal: uint32(m.PointsTotal)})
	}
	return out, nil
}

func (s *Server) RecordTitle(ctx context.Context, req *pb.RecordTitleRequest) (*pb.RecordTitleResponse, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	title, err := s.svc.RecordTitle(ctx, ref(req.GetRef()), req.GetAccount(), req.GetTitleName(), req.GetPlayedUnix())
	if err != nil {
		return nil, mapErr(err)
	}
	return &pb.RecordTitleResponse{Title: title}, nil
}

func (s *Server) MapTitle(ctx context.Context, req *pb.MapTitleRequest) (*pb.MapTitleResponse, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	var cross *bool
	if req.CrossNetwork != nil {
		v := req.GetCrossNetwork()
		cross = &v
	}
	if err := s.svc.Store.MapTitle(ctx, req.GetTitle(), req.GetName(), req.GetNetwork(), req.GetNativeId(), cross); err != nil {
		return nil, mapErr(err)
	}
	return &pb.MapTitleResponse{Title: req.GetTitle()}, nil
}

func mapErr(err error) error {
	switch {
	case errors.Is(err, service.ErrBadAccount), errors.Is(err, service.ErrBadRequest), errors.Is(err, store.ErrBadGrade):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, service.ErrTooLarge):
		return status.Error(codes.ResourceExhausted, err.Error())
	case errors.Is(err, store.ErrConflict):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, store.ErrNoTitle), errors.Is(err, pgx.ErrNoRows):
		return status.Error(codes.NotFound, err.Error())
	}
	return status.Error(codes.Internal, "achievements service error")
}
