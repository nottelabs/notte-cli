package connector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// Previewer is the dry-run half of the import, split out so the revision rule
// can be tested without a server.
type Previewer interface {
	Preview(ctx context.Context, body []byte) (*ImportResult, error)
}

// probeRevision is sent only in a dry run, to learn what an environment holds
// when the revision this checkout knows is too old to ask with: the API
// refuses a stale revision even in a preview. A dry run writes nothing, so
// the number is never stored.
const probeRevision = 1<<31 - 1

// Plan is one connector's import, decided and previewed.
type Plan struct {
	Bundle Bundle
	// Body is exactly what was previewed, and what an apply sends.
	Body          []byte
	BundleSHA256  string
	ContentSHA256 string
	// Preview is the dry run of Body. For a connector that is already up to
	// date it is derived rather than fetched: with the environment's own
	// revision and nothing changed, an import is a no_change by definition.
	Preview *ImportResult
}

// Writes reports whether applying the plan changes the environment.
func (p *Plan) Writes() bool { return p.Preview.Action != "no_change" }

// StaleError is an environment holding a newer revision than this checkout
// knows, with different contents.
type StaleError struct {
	Slug   string
	Remote int
	Known  int
}

func (e *StaleError) Error() string {
	known := "none"
	if e.Known > 0 {
		known = fmt.Sprint(e.Known)
	}
	return fmt.Sprintf("the environment holds revision %d of %s with different contents, and this checkout knows revision %s; "+
		"deploying would overwrite a change it has not seen", e.Remote, e.Slug, known)
}

// PlanImport chooses the revision a bundle deploys as and previews it.
//
// Revisions are derived, never hand-maintained, from two numbers: known, the
// highest revision this checkout has deployed or adopted (notte.lock.json, or
// connector.toml's revision for a connector that predates the stack), and the
// environment's own, from a preview.
//
//   - Nothing installed: the bundle is created at known+1.
//   - Installed with the same contents: nothing is written, whatever the
//     numbers, and the environment's revision becomes the known one.
//   - Installed with different contents at a revision this checkout knows:
//     the next revision, one above the environment's.
//   - Installed with different contents at a newer revision: refused. That
//     revision was written from another checkout, and replacing it would
//     silently undo a change. This is the property managed-auth's
//     hand-bumped revisions gave: an older checkout carried an older number,
//     and the API refused it as stale.
//
// The API refuses the same revision with different contents itself, so the
// next revision is always one it accepts.
func PlanImport(ctx context.Context, pv Previewer, b Bundle, known int) (*Plan, error) {
	content, err := b.ContentSHA256()
	if err != nil {
		return nil, err
	}
	slug, _ := b.Template["slug"].(string)

	preview := func(revision int) (*Plan, error) {
		nb := b
		nb.Revision = revision
		body, digest, err := nb.Body()
		if err != nil {
			return nil, err
		}
		res, err := pv.Preview(ctx, body)
		if err != nil {
			return nil, err
		}
		if res.BundleSHA256 != digest {
			// The API hashed something other than what was sent. Applying
			// would install contents nobody previewed.
			return nil, fmt.Errorf("the API echoed bundle SHA-256 %s for a bundle whose SHA-256 is %s; nothing was written",
				res.BundleSHA256, digest)
		}
		return &Plan{Bundle: nb, Body: body, BundleSHA256: digest, ContentSHA256: content, Preview: res}, nil
	}

	first, err := preview(known + 1)
	var refused *HTTPError
	if errors.As(err, &refused) && refused.Status == http.StatusConflict {
		// The environment is ahead of known+1, which the API calls stale even
		// in a dry run. Ask again with a revision it cannot call stale, only
		// to learn what it holds.
		first, err = preview(probeRevision)
	}
	if err != nil {
		return nil, err
	}

	res := first.Preview
	if res.PreviousRevision == nil {
		if first.Bundle.Revision == probeRevision {
			// Not reachable through the API: nothing installed is never stale.
			return nil, fmt.Errorf("the API refused revision %d of %s as stale, yet reports nothing installed", known+1, slug)
		}
		return first, nil
	}
	remote := *res.PreviousRevision

	if !res.ContentChanged() {
		nb := b
		nb.Revision = remote
		body, digest, err := nb.Body()
		if err != nil {
			return nil, err
		}
		return &Plan{Bundle: nb, Body: body, BundleSHA256: digest, ContentSHA256: content, Preview: &ImportResult{
			Slug: slug, Action: "no_change", DryRun: true, PreviousRevision: &remote, Revision: remote,
			BundleSHA256: digest, TargetStateSHA256: res.TargetStateSHA256,
		}}, nil
	}

	if remote > known {
		return nil, &StaleError{Slug: slug, Remote: remote, Known: known}
	}
	if next := remote + 1; next != first.Bundle.Revision {
		return preview(next)
	}
	return first, nil
}
