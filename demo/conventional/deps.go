package conventional

import (
	"context"

	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/domain"
)

// ArtifactCatalog fetches artifact provenance records and vulnerability scan reports.
type ArtifactCatalog interface {
	LookupArtifact(ctx context.Context, id domain.ArtifactID) (domain.ArtifactRecord, error)
	LookupVulnReport(ctx context.Context, digest string) (domain.VulnReport, error)
}

// AuthorLookup resolves an author handle to an AuthorProfile.
type AuthorLookup interface {
	LookupAuthor(ctx context.Context, handle domain.AuthorHandle) (domain.AuthorProfile, error)
}

// EmailAuthorLookup resolves a commit author email address to an AuthorHandle.
type EmailAuthorLookup interface {
	LookupAuthorByEmail(ctx context.Context, email string) (domain.AuthorHandle, error)
}

// TicketRouter resolves a release ticket ID to its target deployment environment.
type TicketRouter interface {
	LookupTicketEnv(ctx context.Context, ticketID domain.TicketID) (domain.Environment, error)
}

// Directory combines author profile, email, and ticket routing lookups.
// *directory.Client satisfies this interface.
type Directory interface {
	AuthorLookup
	EmailAuthorLookup
	TicketRouter
}

// CommitLookup resolves a git commit SHA to commit provenance metadata.
// *gitrepo.Client satisfies this interface.
type CommitLookup interface {
	LookupCommit(ctx context.Context, sha domain.CommitSHA) (domain.CommitRecord, error)
}

// DigestVerifier verifies cryptographic signatures over artifact digests.
// *keystore.Store satisfies this interface.
type DigestVerifier interface {
	VerifyDigest(ctx context.Context, keyID, digest, signatureB64 string) (bool, error)
}

// FreezeWindowReader loads the current deployment freeze window configuration.
// *policyfile.Store satisfies this interface.
type FreezeWindowReader interface {
	ReadFreezeWindow(ctx context.Context) (domain.FreezeWindow, error)
}

// PromotionLedger records committed promotions and lists promotion history.
// *ledger.Ledger satisfies this interface.
type PromotionLedger interface {
	RecordPromotion(ctx context.Context, in ledger.RecordInput) (domain.PromotionReceipt, error)
	ListPromotions() []domain.PromotionReceipt
}
