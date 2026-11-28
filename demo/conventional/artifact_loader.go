package conventional

import (
	"context"
	"errors"
	"fmt"

	"github.com/dustinheestand/godi/demo/collab/keystore"
	"github.com/dustinheestand/godi/demo/domain"
)

// ArtifactSnapshot bundles an artifact's provenance record with its verified
// signature state, security vulnerability scan report, and builder risk score.
type ArtifactSnapshot struct {
	Record      domain.ArtifactRecord
	SigCheck    domain.SignatureCheck
	Vulns       domain.VulnReport
	BuilderRisk domain.AuthorRiskScore
}

// ArtifactLoader fetches artifact records, verifies cryptographic signatures,
// retrieves vulnerability scan reports, and resolves artifact builder risk
// concurrently with per-ID and per-builder deduplication.
type ArtifactLoader struct {
	catalog  ArtifactCatalog
	verifier DigestVerifier
	authors  AuthorStandingResolver
}

// NewArtifactLoader constructs an ArtifactLoader from narrow collaborator interfaces.
func NewArtifactLoader(catalog ArtifactCatalog, verifier DigestVerifier, authors AuthorStandingResolver) *ArtifactLoader {
	return &ArtifactLoader{
		catalog:  catalog,
		verifier: verifier,
		authors:  authors,
	}
}

func (l *ArtifactLoader) withAuthors(authors AuthorStandingResolver) *ArtifactLoader {
	return &ArtifactLoader{
		catalog:  l.catalog,
		verifier: l.verifier,
		authors:  authors,
	}
}

// VerifySignature verifies an artifact's digest signature against the configured
// DigestVerifier, classifying missing, unknown-key, invalid, and valid states.
func (l *ArtifactLoader) VerifySignature(ctx context.Context, art domain.ArtifactRecord) (domain.SignatureCheck, error) {
	if art.KeyID == "" || art.Signature == "" {
		return domain.SignatureCheck{State: domain.SignatureUnsigned}, nil
	}
	valid, err := l.verifier.VerifyDigest(ctx, art.KeyID, art.Digest, art.Signature)
	if err != nil {
		if errors.Is(err, keystore.ErrUnknownKey) {
			return domain.SignatureCheck{KeyID: art.KeyID, State: domain.SignatureUntrustedKey}, nil
		}
		return domain.SignatureCheck{}, fmt.Errorf("verifying signature for %q: %w", art.ID, err)
	}
	if !valid {
		return domain.SignatureCheck{KeyID: art.KeyID, State: domain.SignatureInvalid}, nil
	}
	return domain.SignatureCheck{KeyID: art.KeyID, State: domain.SignatureValid}, nil
}

// Load fetches a single artifact record and then concurrently verifies its
// signature, fetches its vulnerability report, and resolves its builder's risk
// score when BuiltBy is set.
func (l *ArtifactLoader) Load(ctx context.Context, id domain.ArtifactID) (ArtifactSnapshot, error) {
	art, err := l.catalog.LookupArtifact(ctx, id)
	if err != nil {
		return ArtifactSnapshot{}, fmt.Errorf("looking up artifact %q: %w", id, err)
	}

	var (
		sig         domain.SignatureCheck
		vulns       domain.VulnReport
		builderRisk domain.AuthorRiskScore
	)
	g := newErrGroup(ctx)
	g.Go(func(ctx context.Context) error {
		sc, err := l.VerifySignature(ctx, art)
		if err != nil {
			return err
		}
		sig = sc
		return nil
	})
	g.Go(func(ctx context.Context) error {
		rep, err := l.catalog.LookupVulnReport(ctx, art.Digest)
		if err != nil {
			return fmt.Errorf("looking up vuln report for %q: %w", art.Digest, err)
		}
		vulns = rep
		return nil
	})
	if art.BuiltBy != "" {
		g.Go(func(ctx context.Context) error {
			st, err := l.authors.ResolveByHandle(ctx, art.BuiltBy)
			if err != nil {
				return fmt.Errorf("resolving builder for artifact %q: %w", art.ID, err)
			}
			builderRisk = st.Risk
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return ArtifactSnapshot{}, err
	}
	return ArtifactSnapshot{Record: art, SigCheck: sig, Vulns: vulns, BuilderRisk: builderRisk}, nil
}

// LoadMany deduplicates ids and loads all unique artifacts concurrently,
// guaranteeing at most one lookup, scan, and signature verification per ID
// and deduplicating builder author lookups across artifacts.
func (l *ArtifactLoader) LoadMany(ctx context.Context, ids []domain.ArtifactID) (map[domain.ArtifactID]ArtifactSnapshot, error) {
	uniqueIDs := uniqueArtifactIDs(ids)
	fetched := make([]ArtifactSnapshot, len(uniqueIDs))

	g := newErrGroup(ctx)
	loader := l
	if r, ok := l.authors.(*AuthorResolver); ok {
		scope := r.NewScope(g.ctx)
		defer scope.Wait()
		loader = l.withAuthors(scope)
	}
	for i, id := range uniqueIDs {
		g.Go(func(ctx context.Context) error {
			snap, err := loader.Load(ctx, id)
			if err != nil {
				return err
			}
			fetched[i] = snap
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}

	out := make(map[domain.ArtifactID]ArtifactSnapshot, len(uniqueIDs))
	for i, id := range uniqueIDs {
		out[id] = fetched[i]
	}
	return out, nil
}

func uniqueArtifactIDs(ids []domain.ArtifactID) []domain.ArtifactID {
	seen := make(map[domain.ArtifactID]struct{}, len(ids))
	unique := make([]domain.ArtifactID, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	return unique
}
