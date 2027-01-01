package gatekeeper

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/collab/directory/directorytest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type authorProfileController struct {
	directory *directorytest.Controller
}

func setUpAuthorProfile(t *testing.T) (
	source.Source[AuthorEntityScope, domain.AuthorProfile],
	*authorProfileController,
) {
	t.Helper()
	dirMod, dirCtrl := directorytest.Module(t)
	ctrl := &authorProfileController{directory: dirCtrl}
	sut := buildWithFx[source.Source[AuthorEntityScope, domain.AuthorProfile]](t,
		provideAuthorProfile(),
		dirMod,
		fx.Supply(&http.Client{}),
	)
	return sut, ctrl
}

func TestAuthorProfileSource_looksUpSeededProfile(t *testing.T) {
	sut, ctrl := setUpAuthorProfile(t)
	want := domain.AuthorProfile{Handle: "alice", TenureDays: 420, SecurityTrained: true, RecentIncidents: 0}
	ctrl.directory.SeedAuthor(want)

	ctx := scope.EnterKeyed[AuthorEntityScope](t.Context())
	got, err := sut(ctx, AuthorEntityScope{Handle: "alice"})
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("AuthorProfile mismatch (-want +got):\n%s", diff)
	}
}

func TestAuthorProfileSource_notFoundWhenAuthorAbsent(t *testing.T) {
	sut, _ := setUpAuthorProfile(t)

	ctx := scope.EnterKeyed[AuthorEntityScope](t.Context())
	if _, err := sut(ctx, AuthorEntityScope{Handle: "ghost"}); !errors.Is(err, directory.ErrNotFound) {
		t.Fatalf("got err %v, want directory.ErrNotFound", err)
	}
}

func TestAuthorProfileSource_propagatesDirectoryBackendError(t *testing.T) {
	sut, ctrl := setUpAuthorProfile(t)
	ctrl.directory.FailAuthorLookups(http.StatusServiceUnavailable)

	ctx := scope.EnterKeyed[AuthorEntityScope](t.Context())
	if _, err := sut(ctx, AuthorEntityScope{Handle: "alice"}); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("got err %v, want HTTP 503 error", err)
	}
}
