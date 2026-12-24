package gcp_test

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"

	"cloud.google.com/go/run/apiv2/runpb"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider/gcp"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider/providertest"
)

const parent = "projects/demo/locations/europe-west1"

// stubServer is an in-process Cloud Run API served on a loopback port.
// ListServices honours page_size and page_token, as the real API does.
type stubServer struct {
	runpb.UnimplementedServicesServer
	services []provider.Service // served in this order
	maxPage  int                // the API may return fewer than page_size, 0 for no limit
	failList bool
	failGet  bool
}

func (s *stubServer) ListServices(_ context.Context, req *runpb.ListServicesRequest) (*runpb.ListServicesResponse, error) {
	if s.failList {
		return nil, status.Error(codes.PermissionDenied, "denied")
	}
	if req.GetParent() != parent {
		return nil, status.Error(codes.InvalidArgument, "bad parent "+req.GetParent())
	}
	if n := req.GetPageSize(); n < 1 || n > provider.MaxPageSize {
		return nil, status.Error(codes.OutOfRange, "unbounded page")
	}
	start, err := stubStart(req.GetPageToken(), len(s.services))
	if err != nil {
		return nil, err
	}
	end := min(start+s.pageSize(req), len(s.services))
	var out []*runpb.Service
	for _, svc := range s.services[start:end] {
		out = append(out, &runpb.Service{Name: parent + "/services/" + svc.Name, Uri: svc.URL})
	}
	next := ""
	if end < len(s.services) {
		next = strconv.Itoa(end)
	}
	return &runpb.ListServicesResponse{Services: out, NextPageToken: next}, nil
}

// stubStart turns a page token into an index into the services.
func stubStart(token string, n int) (int, error) {
	if token == "" {
		return 0, nil
	}
	i, err := strconv.Atoi(token)
	if err != nil || i < 0 || i > n {
		return 0, status.Error(codes.InvalidArgument, "bad page token "+token)
	}
	return i, nil
}

// pageSize is the page size to serve. A request without one is refused by the
// tests: every upstream call must be bounded.
func (s *stubServer) pageSize(req *runpb.ListServicesRequest) int {
	size := int(req.GetPageSize())
	if s.maxPage > 0 {
		return min(size, s.maxPage)
	}
	return size
}

func (s *stubServer) GetService(_ context.Context, req *runpb.GetServiceRequest) (*runpb.Service, error) {
	if s.failGet {
		return nil, status.Error(codes.Unavailable, "down")
	}
	// A bad name is not NotFound here, so only the client's own check gives ErrNotFound.
	name, ok := strings.CutPrefix(req.GetName(), parent+"/services/")
	if !ok || !provider.ValidName(name) {
		return nil, status.Error(codes.InvalidArgument, "bad name "+req.GetName())
	}
	for _, svc := range s.services {
		if name == svc.Name {
			return &runpb.Service{Name: req.GetName(), Uri: svc.URL}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "no such service")
}

func newProvider(t *testing.T, stub *stubServer) *gcp.Provider {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	runpb.RegisterServicesServer(srv, stub)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	p, err := gcp.New(context.Background(), "demo", "europe-west1",
		option.WithEndpoint(lis.Addr().String()),
		option.WithoutAuthentication(),
		option.WithGRPCDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func TestContract(t *testing.T) {
	providertest.Run(t, func(t *testing.T, services []provider.Service) provider.Provider {
		return newProvider(t, &stubServer{services: services})
	})
}

func TestContractWithShortUpstreamPages(t *testing.T) {
	providertest.Run(t, func(t *testing.T, services []provider.Service) provider.Provider {
		return newProvider(t, &stubServer{services: services, maxPage: 1})
	})
}

func TestName(t *testing.T) {
	if got := newProvider(t, &stubServer{}).Name(); got != "gcp" {
		t.Errorf("Name() = %q", got)
	}
}

func TestAPIErrorsAreWrapped(t *testing.T) {
	p := newProvider(t, &stubServer{failList: true, failGet: true})
	if _, _, err := p.ListServices(context.Background(), provider.Page{}); err == nil || errors.Is(err, provider.ErrNotFound) {
		t.Errorf("ListServices err = %v, want a non-NotFound error", err)
	}
	if _, err := p.GetService(context.Background(), "hello"); err == nil || errors.Is(err, provider.ErrNotFound) {
		t.Errorf("GetService err = %v, want a non-NotFound error", err)
	}
}
