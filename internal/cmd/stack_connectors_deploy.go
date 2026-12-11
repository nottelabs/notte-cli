package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/connector"
	"github.com/nottelabs/notte-cli/internal/project"
)

// connPlan is one connector's import, previewed.
type connPlan struct {
	conn project.Connector
	cfg  project.ConnectorConfig
	slug string
	plan *connector.Plan
	// diff is the field-level change, one line per field, old value beside
	// new when the environment would say what it holds.
	diff []string
}

func (cp *connPlan) label() string {
	if cp.slug != cp.conn.Name {
		return fmt.Sprintf("%s (connector %s)", cp.conn.Name, cp.slug)
	}
	return cp.conn.Name + " (connector)"
}

// verb is what the import does: create, update or no_change.
func (cp *connPlan) verb() string { return cp.plan.Preview.Action }

func (cp *connPlan) revisions() string {
	if prev := cp.plan.Preview.PreviousRevision; prev != nil {
		return fmt.Sprintf("revision %d → %d", *prev, cp.plan.Bundle.Revision)
	}
	return fmt.Sprintf("revision %d", cp.plan.Bundle.Revision)
}

// connectorClient is the managed-auth client for the deploy's environment.
func connectorClient(prep *prepared) *connector.Client {
	c := prep.target.client
	return &connector.Client{HTTP: c.HTTPClient(), BaseURL: c.BaseURL(), APIKey: c.APIKey()}
}

// planConnectors previews every selected connector against env and decides
// its revision. Any connector that cannot be planned stops the deploy before
// anything at all is written, with every such connector named.
func planConnectors(cmd *cobra.Command, prep *prepared, lock *project.Lock, env string) ([]*connPlan, error) {
	if len(prep.connectors) == 0 {
		return nil, nil
	}
	client := connectorClient(prep)
	var plans []*connPlan
	var failures []string
	for _, c := range prep.connectors {
		cc := prep.connConfig[c.Dir]
		slug := cc.SlugFor(c.Name)
		known := cc.Revision
		if st, ok := lock.ConnectorState(slug, env); ok && st.Revision > known {
			known = st.Revision
		}
		b := connectorBundle(c, cc, prep.connArtifacts[c.Dir])

		ctx, cancel := GetContextWithTimeout(cmd.Context())
		plan, err := connector.PlanImport(ctx, client, b, known)
		cancel()
		var refused *connector.HTTPError
		if errors.As(err, &refused) && (refused.Status == http.StatusUnauthorized || refused.Status == http.StatusForbidden) {
			// The key, not the connector: every other one would be refused
			// the same way.
			return nil, fmt.Errorf("%s refused to import %s: %w\n"+
				"  importing a connector needs the Managed Auth Connectors organization's key for %s,\n"+
				"  set as api_key in [env.%s]; nothing was written", env, slug, err, env, env)
		}
		if err != nil {
			failures = append(failures, fmt.Sprintf("  %s: %s", slug, explainPlanError(err, c, cc, env)))
			continue
		}
		plans = append(plans, &connPlan{conn: c, cfg: cc, slug: slug, plan: plan})
	}
	if len(failures) > 0 {
		return nil, fmt.Errorf("%d connector(s) cannot be deployed to %s; nothing was written:\n%s",
			len(failures), env, strings.Join(failures, "\n"))
	}
	describeChanges(cmd, client, plans)
	return plans, nil
}

// explainPlanError adds the way out to a refusal deploy can explain.
func explainPlanError(err error, c project.Connector, cc project.ConnectorConfig, env string) string {
	var stale *connector.StaleError
	if errors.As(err, &stale) {
		where := cc.Source
		if where == "" {
			where = fmt.Sprintf("[connectors.%s] in %s", c.Name, project.ConfigName)
		}
		return fmt.Sprintf("%s holds revision %d with different contents, and this checkout knows revision %d.\n"+
			"    it was deployed from somewhere else, and overwriting it would undo that change.\n"+
			"    update this checkout (its %s records what it deployed); or, to replace revision %d on purpose,\n"+
			"    set revision = %d in %s",
			env, stale.Remote, stale.Known, project.LockName, stale.Remote, stale.Remote, where)
	}
	return err.Error()
}

// describeChanges fills each plan's field-level diff. The preview names the
// fields that change; the old values come from the catalog listing, fetched
// once. Without them the diff still names every field.
func describeChanges(cmd *cobra.Command, client *connector.Client, plans []*connPlan) {
	needOld := false
	for _, cp := range plans {
		if cp.verb() == "update" && len(cp.plan.Preview.MetadataChanges) > 0 {
			needOld = true
		}
	}
	var current map[string]connector.AdminTemplate
	if needOld {
		ctx, cancel := GetContextWithTimeout(cmd.Context())
		var err error
		current, err = client.AdminTemplates(ctx)
		cancel()
		if err != nil {
			PrintInfo("  note: old values unavailable (" + err.Error() + "); showing new values only")
		}
	}

	for _, cp := range plans {
		res := cp.plan.Preview
		tmpl := cp.plan.Bundle.Template
		switch cp.verb() {
		case "create":
			keys := make([]string, 0, len(tmpl))
			for k := range tmpl {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				cp.diff = append(cp.diff, fmt.Sprintf("%s: %s", k, display(tmpl[k])))
			}
		case "update":
			old := current[cp.slug]
			for _, field := range res.MetadataChanges {
				if old != nil {
					cp.diff = append(cp.diff, fmt.Sprintf("%s: %s → %s", field, display(old[field]), display(tmpl[field])))
				} else {
					cp.diff = append(cp.diff, fmt.Sprintf("%s: → %s", field, display(tmpl[field])))
				}
			}
		}
		if cp.verb() != "no_change" {
			for _, role := range []struct {
				name    string
				changed bool
				src     string
			}{{"login", res.LoginChanged, cp.plan.Bundle.Login.Source}, {"verifier", res.VerifierChanged, cp.plan.Bundle.Verifier.Source}} {
				if role.changed {
					cp.diff = append(cp.diff, fmt.Sprintf("%s code: new version %s", role.name, short(connector.SourceSHA256(role.src))))
				}
			}
		}
	}
}

// display renders a template value the way the TOML spelled it.
func display(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// "Email & password", not "Email \u0026 password".
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// printPlan lists every write a deploy is about to make, or would make.
func printPlan(writes []plannedWrite, conns []*connPlan, env string) {
	verb := "About to write"
	if stackDeployDryRun {
		verb = "Would write"
	}
	parts := []string{}
	if len(writes) > 0 {
		parts = append(parts, fmt.Sprintf("%d function(s)", len(writes)))
	}
	if len(conns) > 0 {
		parts = append(parts, fmt.Sprintf("%d connector(s)", len(conns)))
	}
	PrintInfo(fmt.Sprintf("\n%s %s to %s:", verb, strings.Join(parts, " and "), env))
	for _, w := range writes {
		line := fmt.Sprintf("  %-7s %-24s", w.verb(), w.fn.ID())
		if w.upload {
			line += " " + short(w.artifact.ArtifactSHA256)
		}
		if note := w.projectNote(); note != "" {
			line += "  " + note
		}
		if w.movedFrom != "" {
			line += "  (moved from " + w.movedFrom + ")"
		}
		PrintInfo(line)
	}
	for _, cp := range conns {
		PrintInfo(fmt.Sprintf("  %-7s %-24s %s", cp.verb(), cp.label(), cp.revisions()))
		for _, d := range cp.diff {
			PrintInfo("            " + d)
		}
	}
}

// adoptUnchanged records, for each connector env already holds with these
// contents, the revision it holds. Nothing is written to the API.
func adoptUnchanged(conns []*connPlan, lock *project.Lock, env, root string) error {
	changed := false
	for _, cp := range conns {
		if cp.plan.Writes() {
			continue
		}
		// Nothing was imported, so there is no imported bundle to record. The
		// digest of one this checkout imported at the same revision stays;
		// otherwise it is unknown and left empty, never the local bundle's,
		// which may carry role copy the environment does not have.
		next := project.ConnectorState{Revision: cp.plan.Bundle.Revision, ContentSHA256: cp.plan.ContentSHA256}
		prev, ok := lock.ConnectorState(cp.slug, env)
		if ok && prev.Revision == next.Revision {
			next.BundleSHA256 = prev.BundleSHA256
		}
		if ok && prev == next {
			continue
		}
		lock.RecordConnector(cp.slug, env, next)
		changed = true
	}
	if !changed {
		return nil
	}
	return lock.Save(root)
}

// applyConnectorWrites imports each planned connector under the digest its
// preview returned, recording each in the lock as it lands.
func applyConnectorWrites(cmd *cobra.Command, prep *prepared, lock *project.Lock, env string,
	conns []*connPlan,
) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(conns))
	if len(conns) == 0 {
		return out, nil
	}
	client := connectorClient(prep)
	for _, cp := range conns {
		ctx, cancel := GetContextWithTimeout(cmd.Context())
		res, err := client.Apply(ctx, cp.plan.Body, cp.plan.Preview.TargetStateSHA256)
		cancel()
		if err != nil {
			// Record nothing: the import did not land. Connectors before this
			// one did, and are already in the lock.
			return nil, fmt.Errorf("%s: %w", cp.slug, err)
		}
		if res.BundleSHA256 != cp.plan.BundleSHA256 {
			return nil, fmt.Errorf("%s: the API applied bundle SHA-256 %s, not the %s that was previewed",
				cp.slug, res.BundleSHA256, cp.plan.BundleSHA256)
		}
		lock.RecordConnector(cp.slug, env, project.ConnectorState{
			Revision: res.Revision, ContentSHA256: cp.plan.ContentSHA256, BundleSHA256: res.BundleSHA256,
		})
		if err := lock.Save(prep.cfg.Root); err != nil {
			return nil, err
		}
		verb := res.Action + "d"
		PrintInfo(fmt.Sprintf("  %s  %-24s %s", verb, cp.label(), cp.revisions()))
		out = append(out, connectorJSON(cp, res, verb))
	}
	return out, nil
}

func connectorJSON(cp *connPlan, res *connector.ImportResult, action string) map[string]any {
	return map[string]any{
		"name": cp.conn.Name, "slug": cp.slug, "action": action,
		"previous_revision": res.PreviousRevision, "revision": cp.plan.Bundle.Revision,
		"metadata_changes": res.MetadataChanges, "login_changed": res.LoginChanged,
		"verifier_changed": res.VerifierChanged, "bundle_sha256": cp.plan.BundleSHA256,
		"changes": cp.diff,
	}
}

func connectorsJSON(conns []*connPlan) []map[string]any {
	out := make([]map[string]any, 0, len(conns))
	for _, cp := range conns {
		out = append(out, connectorJSON(cp, cp.plan.Preview, cp.verb()))
	}
	return out
}

// plannedJSON is the function writes a dry run would make.
func plannedJSON(writes []plannedWrite) []map[string]any {
	out := make([]map[string]any, 0, len(writes))
	for _, w := range writes {
		entry := map[string]any{"name": w.fn.ID(), "action": w.verb()}
		if w.existingID != "" {
			entry["function_id"] = w.existingID
		}
		if w.upload {
			entry["artifact_sha256"] = w.artifact.ArtifactSHA256
		}
		if w.project != nil {
			entry["project"] = *w.project
		}
		if w.movedFrom != "" {
			entry["moved_from"] = w.movedFrom
		}
		out = append(out, entry)
	}
	return out
}
