package cmd

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/bundle"
	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/project"
)

var (
	stackDeployDryRun      bool
	stackDeployYes         bool
	stackDeployForceCreate bool
	stackDeployAllowSecret bool
)

var stackDeployCmd = &cobra.Command{
	Use:   "deploy [target]",
	Short: "Build, validate and upload every function and connector",
	Long: `Bundle each function, validate it against the runtime, upload what
changed, and apply any schedules.

A function is uploaded only when its sources have changed since the last
deploy to this environment, tracked per environment in notte.lock.json.

A managed-auth connector is imported with both roles together through
POST /managed-auth/templates/import: a dry run first, whose field-level diff is
shown, then the import, which the API refuses if the template changed after
the dry run. Revisions are derived: the next one above what the environment
holds, recorded per environment in notte.lock.json. An environment holding a
newer revision than this checkout knows is never overwritten. Importing needs
the API key of the Managed Auth Connectors organization for that environment.

--dry-run shows all of it and writes nothing.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runStackDeploy,
}

func init() {
	stackCmd.AddCommand(stackDeployCmd)
	stackDeployCmd.Flags().BoolVar(&stackDeployYes, "yes", false, "Do not ask before writing")
	stackDeployCmd.Flags().BoolVar(&stackDeployDryRun, "dry-run", false,
		"Show what would be written, previewing each connector import, and write nothing")
	stackDeployCmd.Flags().BoolVar(&stackDeployForceCreate, "force-create", false,
		"Create even when a function of the same name already exists remotely")
	stackDeployCmd.Flags().BoolVar(&stackDeployAllowSecret, "allow-missing-secrets", false,
		"Schedule even when required secrets are not configured")
}

// plannedWrite is one function about to be created, updated or moved.
type plannedWrite struct {
	fn       project.Function
	artifact *bundle.Result
	// existingID is empty for a create.
	existingID string
	// upload is false when only the function's project changes.
	upload bool
	// project is the project to send, nil to send none. On a create it is the
	// folder's project; on an update it is set only when the project changes,
	// and "" takes the function out of the project deploy put it in.
	project *string
	// recorded is the project the lock says deploy last set, kept when
	// project is nil.
	recorded string
	// movedFrom is the function's old path in the lock when its folder moved:
	// the same function, found by its deployed name, now somewhere else.
	movedFrom string
}

// verb is what the write does, for the prompt and the report.
func (w plannedWrite) verb() string {
	switch {
	case w.existingID == "":
		return "create"
	case !w.upload:
		return "move"
	}
	return "update"
}

// projectNote describes the project a write sends, "" when it sends none.
func (w plannedWrite) projectNote() string {
	switch {
	case w.project == nil:
		return ""
	case *w.project == "":
		return fmt.Sprintf("out of project %q", w.recorded)
	}
	return fmt.Sprintf("into project %q", *w.project)
}

func runStackDeploy(cmd *cobra.Command, args []string) error {
	target := ""
	if len(args) == 1 {
		target = args[0]
	}
	cfg, selected, connectors, err := selectStack(target)
	if err != nil {
		return err
	}
	// Every function on disk, not only the selected ones: a lock entry whose
	// path is gone is a function that moved or was removed.
	all, err := project.Discover(cfg)
	if err != nil {
		return err
	}

	// Validation runs first and in full. Uploading code that check would have
	// rejected just moves the failure somewhere more expensive.
	prep, err := prepareStack(cmd, cfg, selected, connectors)
	if err != nil {
		return err
	}
	if prep.failed > 0 {
		reportChecked(prep.results, prep.failed)
		return fmt.Errorf("%d %s failed validation; nothing was uploaded", prep.failed, unitNoun(prep))
	}

	lock, err := project.LoadLock(prep.cfg.Root)
	if err != nil {
		return err
	}

	// The same client the runtime report came from, so the endpoint that was
	// validated against is the endpoint written to.
	env := prep.target.Env
	client := prep.target.client
	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	var writes []plannedWrite
	var unchanged []string
	if len(prep.selected) > 0 {
		remote, err := listAllFunctions(ctx, client)
		if err != nil {
			return err
		}
		present := make(map[string]bool, len(all))
		for _, fn := range all {
			present[fn.Entrypoint] = true
		}
		writes, unchanged, err = planWrites(prep, lock, env, remote, present, stackDeployForceCreate)
		if err != nil {
			return err
		}
	}

	// Connectors are planned in full before anything is written, functions
	// included: a connector the environment refuses stops the deploy while it
	// is still free to stop.
	conns, err := planConnectors(cmd, prep, lock, env)
	if err != nil {
		return err
	}
	var connWrites []*connPlan
	for _, cp := range conns {
		if cp.plan.Writes() {
			connWrites = append(connWrites, cp)
		}
	}

	for _, name := range unchanged {
		PrintInfo(fmt.Sprintf("  unchanged  %s", name))
	}
	for _, cp := range conns {
		if !cp.plan.Writes() {
			PrintInfo(fmt.Sprintf("  unchanged  %-24s revision %d", cp.label(), cp.plan.Bundle.Revision))
		}
	}

	if stackDeployDryRun {
		if len(writes) > 0 || len(connWrites) > 0 {
			printPlan(writes, connWrites, env)
		}
		return PrintResult("\ndry run: nothing was written", map[string]any{
			"env": env, "dry_run": true, "unchanged": unchanged,
			"functions": plannedJSON(writes), "connectors": connectorsJSON(conns),
		})
	}

	// A connector the environment already holds with these contents is
	// adopted: nothing is written, but the lock learns its revision.
	if err := adoptUnchanged(conns, lock, env, prep.cfg.Root); err != nil {
		return err
	}

	if len(writes) == 0 && len(connWrites) == 0 {
		return PrintResult("nothing to deploy", map[string]any{
			"unchanged": unchanged, "deployed": []any{}, "connectors": connectorsJSON(conns),
		})
	}

	if err := confirmWrites(writes, connWrites, env); err != nil {
		return err
	}

	// A fresh deadline: the one above was spent on planning, connector
	// previews and the confirmation prompt.
	applyCtx, applyCancel := GetContextWithTimeout(cmd.Context())
	defer applyCancel()
	deployed, refused, err := applyFunctionWrites(applyCtx, client, prep, lock, env, writes)
	if err != nil {
		return err
	}
	connDeployed, err := applyConnectorWrites(cmd, prep, lock, env, connWrites)
	if err != nil {
		return err
	}

	if err := PrintResult("", map[string]any{
		"env": env, "deployed": deployed, "unchanged": unchanged, "schedules_refused": refused,
		"connectors": connDeployed,
	}); err != nil {
		return err
	}
	if refused > 0 {
		// The uploads landed; only the schedules did not. Exit non-zero because
		// something asked for was not done — but never pretend nothing happened.
		return fmt.Errorf("%d schedule(s) not applied because required secrets are missing", refused)
	}
	return nil
}

// applyFunctionWrites uploads each planned function write, recording each in
// the lock as it lands, and applies its metadata and schedule.
func applyFunctionWrites(ctx context.Context, client *api.NotteClient, prep *prepared,
	lock *project.Lock, env string, writes []plannedWrite,
) ([]map[string]any, int, error) {
	if len(writes) == 0 {
		return []map[string]any{}, 0, nil
	}
	configured, err := configuredSecretNames(ctx, client)
	if err != nil {
		return nil, 0, err
	}

	deployed := make([]map[string]any, 0, len(writes))
	var refused int
	for _, w := range writes {
		fc := prep.config[w.fn.ID()]
		if !w.upload {
			// Only the project changed: the code deployed is already this code.
			if err := moveToProject(ctx, client, w, lock, env, prep.cfg.Root); err != nil {
				return nil, 0, err
			}
			PrintInfo(fmt.Sprintf("  moved    %-24s %s", w.fn.ID(), w.projectNote()))
			deployed = append(deployed, map[string]any{
				"name": w.fn.ID(), "function_id": w.existingID, "action": "moved", "project": *w.project,
			})
			continue
		}

		result, err := uploadFunction(ctx, client, fc, w)
		if err != nil {
			// Record nothing: the write did not land.
			return nil, 0, fmt.Errorf("%s: %w", w.fn.ID(), err)
		}

		// The hash advances to what was pushed even though the version may not
		// have been read back. Tying it to the read-back means a transient
		// error on the confirmation mints a duplicate version on the next run.
		// A create carried its project; an update records the old one until
		// the move below lands, so a failed move is retried next time.
		recorded := w.recorded
		if w.existingID == "" && w.project != nil {
			recorded = *w.project
		}
		lock.Record(w.fn.Entrypoint, env, project.EnvState{
			FunctionID:     result.id,
			Version:        result.version,
			SourceSHA256:   w.artifact.SourceSHA256,
			ArtifactSHA256: w.artifact.ArtifactSHA256,
			Project:        recorded,
		})
		if w.movedFrom != "" {
			lock.Forget(w.movedFrom, env)
		}
		if err := lock.Save(prep.cfg.Root); err != nil {
			return nil, 0, err
		}

		verb := w.verb() + "d"
		PrintInfo(fmt.Sprintf("  %s  %-24s %s", verb, w.fn.ID(), result.version))
		entry := map[string]any{
			"name": w.fn.ID(), "function_id": result.id, "version": result.version,
			"action": verb,
		}
		if w.movedFrom != "" {
			PrintInfo("       moved from " + w.movedFrom)
			entry["moved_from"] = w.movedFrom
		}
		if w.project != nil {
			if w.existingID != "" {
				if err := moveToProject(ctx, client, w, lock, env, prep.cfg.Root); err != nil {
					return nil, 0, err
				}
			}
			PrintInfo("       " + w.projectNote())
			entry["project"] = *w.project
		}

		missing := missingSecrets(result.requiredSecrets, configured)
		entry["missing_secrets"] = missing
		// Metadata is applied on every deploy, not only at create. Sending it
		// with the multipart upload sets it once and then never again, so an
		// edit to name or description in notte.toml would silently never
		// reach the deployed function — the gap marketplace still has, where
		// copy is only editable upstream.
		// A metadata failure never fails the deploy. The upload has landed, and
		// refusing the whole command over a catalog field would report a
		// success as a failure — the same mistake the secrets path avoids.
		// self_healing in particular is refused outright for anything the CLI
		// created: it resumes the thread that built the function, and a
		// CLI-deployed one has none.
		changed, err := applyMetadata(ctx, client, fc, deployName(fc, w.fn.Name), result.id)
		if err != nil {
			PrintInfo("       metadata not applied: " + err.Error())
			entry["metadata_error"] = err.Error()
		} else if len(changed) > 0 {
			PrintInfo("       configured " + strings.Join(changed, ", "))
			entry["configured"] = changed
		}

		if len(missing) > 0 {
			PrintInfo(fmt.Sprintf("       missing secrets: %s — it will fail when invoked", strings.Join(missing, ", ")))
			for _, name := range missing {
				// The name is positional; `--name` is not a flag this command
				// takes. A suggestion that fails when pasted is worse than none.
				PrintInfo(fmt.Sprintf("         notte functions secrets set %s <value>", name))
			}
		}

		// Only a function that asked for a schedule can have one refused.
		cron := fc.Cron
		switch {
		case cron == "":
			// nothing to schedule
		case len(missing) > 0 && !stackDeployAllowSecret:
			refused++
			entry["scheduled"] = false
			PrintInfo("       NOT scheduled — a scheduled run would fail preflight (--allow-missing-secrets to override)")
		default:
			if err := applySchedule(ctx, client, result.id, cron, fc.CronVariables); err != nil {
				return nil, 0, fmt.Errorf("%s: schedule: %w", w.fn.ID(), err)
			}
			entry["scheduled"] = true
			PrintInfo(fmt.Sprintf("       scheduled  %s", cron))
		}
		deployed = append(deployed, entry)
	}

	return deployed, refused, nil
}

// confirmWrites shows what is about to be written and asks.
//
// Non-interactive callers must pass --yes rather than being assumed to have
// agreed: marketplace's push refuses without a terminal for the same reason,
// and names the ways out instead of failing silently.
func confirmWrites(writes []plannedWrite, conns []*connPlan, env string) error {
	printPlan(writes, conns, env)
	if stackDeployYes || skipConfirmation {
		return nil
	}
	if !stdinIsTerminal() {
		return fmt.Errorf("refusing to write %d change(s) without confirmation, and there is no terminal to ask.\n"+
			"  pass --yes to proceed, or --dry-run to review first", len(writes)+len(conns))
	}
	ok, err := confirmDeploy(os.Stdin, os.Stderr, env)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("cancelled")
	}
	return nil
}

// stdinIsTerminal reports whether there is someone to ask.
func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// confirmDeploy asks, defaulting to no on a bare Enter or EOF.
func confirmDeploy(in io.Reader, out io.Writer, env string) (bool, error) {
	if _, err := fmt.Fprintf(out, "\nDeploy to %s? [y/N]: ", env); err != nil {
		return false, err
	}
	response, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && err != io.EOF {
		return false, err
	}
	response = strings.TrimSpace(strings.ToLower(response))
	return response == "y" || response == "yes", nil
}

// planWrites decides what deploy writes: each selected function that is new,
// whose sources changed, or whose project folder changed since the last
// deploy to env.
//
// A function's project comes from its folder, never from the remote side,
// which no API response reports. A function outside every project folder
// sends no project, so one the console put in a project stays there; deploy
// takes a function out of a project only when the lock says deploy put it in.
func planWrites(prep *prepared, lock *project.Lock, env string,
	remote []api.FunctionListItemResponse, present map[string]bool, forceCreate bool,
) ([]plannedWrite, []string, error) {
	// Selected functions the lock has no entry for, by the name they deploy
	// as: each could be where a function that left its folder went. Only the
	// selection counts, so deploying the moved one by its path settles it.
	newHere := map[string][]string{}
	for _, fn := range prep.selected {
		if _, known := lock.State(fn.Entrypoint, env); !known {
			name := deployName(prep.config[fn.ID()], fn.Name)
			newHere[name] = append(newHere[name], fn.ID())
		}
	}
	remoteName := make(map[string]string, len(remote))
	for _, f := range remote {
		if f.Name != nil {
			remoteName[f.FunctionId] = *f.Name
		}
	}

	// Functions this lock already tracks in env, at any path. They are never
	// duplicates of a new function: names repeat across projects.
	tracked := map[string]bool{}
	// Lock entries whose path is gone, by the name their function has
	// upstream: a function that moved to another folder is one of these.
	moved := map[string][]string{}
	for _, entry := range lock.Functions {
		st, ok := entry.Envs[env]
		if !ok {
			continue
		}
		tracked[st.FunctionID] = true
		if name, up := remoteName[st.FunctionID]; up && !present[entry.Path] {
			moved[name] = append(moved[name], entry.Path)
		}
	}
	untracked := map[string]string{}
	for _, f := range remote {
		if f.Name != nil && !tracked[f.FunctionId] {
			untracked[*f.Name] = f.FunctionId
		}
	}

	var writes []plannedWrite
	var unchanged []string
	for _, fn := range prep.selected {
		art := prep.artifacts[fn.ID()]
		name := deployName(prep.config[fn.ID()], fn.Name)
		state, known := lock.State(fn.Entrypoint, env)
		w := plannedWrite{
			fn: fn, artifact: art, existingID: state.FunctionID, recorded: state.Project,
			upload: !known || state.SourceSHA256 != art.SourceSHA256,
		}

		if !known {
			switch from := moved[name]; {
			case len(from) == 1 && len(newHere[name]) > 1:
				sort.Strings(newHere[name])
				return nil, nil, fmt.Errorf(
					"%s left its folder, and %s are all new here and named %q, so deploy cannot tell which one it moved to.\n"+
						"  deploy the one it moved to first, on its own:  notte stack deploy <one of the IDs above>",
					from[0], strings.Join(newHere[name], ", "), name)
			case len(from) == 1:
				old, _ := lock.State(from[0], env)
				w.existingID, w.recorded, w.movedFrom = old.FunctionID, old.Project, from[0]
				delete(moved, name)
			case len(from) > 1:
				sort.Strings(from)
				return nil, nil, fmt.Errorf(
					"%s is not in %s, and %d functions named %q left their folders (%s), so deploy cannot tell which one moved to %s.\n"+
						"  remove the entries that are gone from %s, or restore their folders",
					fn.ID(), project.LockName, len(from), name, strings.Join(from, ", "), fn.Entrypoint, project.LockName)
			}
		}

		if w.existingID == "" {
			// Nothing in the lock, but a function of this name upstream that
			// the lock does not track. The API has no unique constraint on
			// name, so creating would silently make a second one while callers
			// keep the id of the first.
			if id, clash := untracked[name]; clash && !forceCreate {
				return nil, nil, fmt.Errorf(
					"%q already exists in %s but is not in %s, so deploying would create a duplicate.\n"+
						"  adopt the existing one:  notte stack pull --env %s\n"+
						"  or create a second:      --force-create   (existing id %s)",
					name, env, project.LockName, env, id)
			}
		}

		w.project = projectToSend(fn, w.recorded, w.existingID == "")
		if !w.upload && w.project == nil {
			unchanged = append(unchanged, fn.ID())
			continue
		}
		writes = append(writes, w)
	}
	return writes, unchanged, nil
}

// projectToSend is the project a write sends, nil for none.
//
// In a project folder, the folder's project, unless the lock says the function
// is already there. Outside any, nothing, unless deploy itself put the function
// in a project it has now left: then "" takes it out again.
func projectToSend(fn project.Function, recorded string, create bool) *string {
	if fn.Project != nil {
		if !create && recorded != "" && project.SameProject(recorded, fn.Project.Name) {
			return nil
		}
		name := fn.Project.Name
		return &name
	}
	if create || recorded == "" {
		return nil
	}
	none := ""
	return &none
}

// moveToProject sends w's project to an existing function, and records it in
// the lock entry at w's path once it has landed.
//
// Unlike catalog metadata, a failure here fails the deploy: the function is in
// the wrong project, and the lock still says where it was, so the next deploy
// tries again.
func moveToProject(ctx context.Context, client *api.NotteClient, w plannedWrite,
	lock *project.Lock, env, root string,
) error {
	resp, err := client.Client().FunctionMetadataUpdateWithResponse(ctx, w.existingID,
		&api.FunctionMetadataUpdateParams{}, api.FunctionMetadataUpdateJSONRequestBody{Project: w.project})
	if err == nil {
		err = HandleAPIResponse(resp.HTTPResponse, resp.Body)
	}
	if err != nil {
		return fmt.Errorf("%s: move %s: %w", w.fn.ID(), w.projectNote(), err)
	}
	st, _ := lock.State(w.fn.Entrypoint, env)
	st.Project = *w.project
	lock.Record(w.fn.Entrypoint, env, st)
	return lock.Save(root)
}

// deployName is the name a function carries upstream.
func deployName(fc project.FunctionConfig, name string) string {
	if fc.Name != "" {
		return fc.Name
	}
	return name
}

func missingSecrets(required []string, configured map[string]bool) []string {
	var missing []string
	for _, name := range required {
		if !configured[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

// configuredSecretNames lists function_env secret names.
//
// Names only. Reading a value writes an audit row and bumps last_used_at, so a
// deploy that reads every secret every run is a bad neighbour to whoever has
// to read that log.
func configuredSecretNames(ctx context.Context, client *api.NotteClient) (map[string]bool, error) {
	namespace := api.FunctionEnv
	resp, err := client.Client().ListSecretsWithResponse(ctx, &api.ListSecretsParams{Namespace: &namespace})
	if err != nil {
		return nil, fmt.Errorf("list secrets: %w", err)
	}
	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	if resp.JSON200 != nil {
		for _, s := range resp.JSON200.Items {
			out[s.Name] = true
		}
	}
	return out, nil
}

type uploadResult struct {
	id              string
	version         string
	requiredSecrets []string
}

func uploadFunction(ctx context.Context, client *api.NotteClient, fc project.FunctionConfig, w plannedWrite) (*uploadResult, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	part, err := writer.CreateFormFile("file", w.fn.Name+".py")
	if err != nil {
		return nil, err
	}
	if _, err := part.Write([]byte(w.artifact.Code)); err != nil {
		return nil, err
	}

	if w.existingID == "" {
		// Only what create needs to exist at all. Everything else is applied
		// afterwards through the metadata endpoint, so the same code path runs
		// whether this is a create or an update.
		if err := writer.WriteField("name", deployName(fc, w.fn.Name)); err != nil {
			return nil, err
		}
		if fc.Shared {
			if err := writer.WriteField("shared", "true"); err != nil {
				return nil, err
			}
		}
		if w.project != nil && *w.project != "" {
			if err := writer.WriteField("project", *w.project); err != nil {
				return nil, err
			}
		}
	}
	_ = writer.Close()

	var fn *api.FunctionResponse
	if w.existingID == "" {
		resp, err := client.Client().FunctionCreateWithBodyWithResponse(ctx,
			&api.FunctionCreateParams{}, writer.FormDataContentType(), &buf)
		if err != nil {
			return nil, err
		}
		if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
			return nil, err
		}
		fn = resp.JSON200
	} else {
		resp, err := client.Client().FunctionUpdateWithBodyWithResponse(ctx, w.existingID,
			&api.FunctionUpdateParams{}, writer.FormDataContentType(), &buf)
		if err != nil {
			return nil, err
		}
		if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
			return nil, err
		}
		fn = resp.JSON200
	}
	if fn == nil {
		return nil, fmt.Errorf("the API accepted the upload but returned no function")
	}

	res := &uploadResult{id: fn.FunctionId, version: fn.LatestVersion}
	if fn.RequiredSecrets != nil {
		res.requiredSecrets = *fn.RequiredSecrets
	}
	return res, nil
}

// applyMetadata pushes the catalog fields notte.toml owns, and reports which
// ones it sent.
//
// It is a no-op when the config sets none, so a project that names nothing
// makes no extra call. self_healing is a pointer in the config precisely so
// that "unset" and "explicitly false" differ: turning a feature off because a
// file did not mention it would be a surprising deploy.
func applyMetadata(ctx context.Context, client *api.NotteClient, fc project.FunctionConfig,
	deployedName, functionID string,
) ([]string, error) {
	body := api.FunctionMetadataUpdateJSONRequestBody{}
	var changed []string

	if fc.Name != "" {
		body.Name = &deployedName
		changed = append(changed, "name")
	}
	if fc.Description != "" {
		body.Description = &fc.Description
		changed = append(changed, "description")
	}
	if fc.Domain != "" {
		body.Domain = &fc.Domain
		changed = append(changed, "domain")
	}
	if fc.Instructions != "" {
		body.Instructions = &fc.Instructions
		changed = append(changed, "instructions")
	}
	if fc.SelfHealing != nil {
		body.SelfHealing = fc.SelfHealing
		changed = append(changed, "self_healing")
	}
	if len(changed) == 0 {
		return nil, nil
	}

	resp, err := client.Client().FunctionMetadataUpdateWithResponse(ctx, functionID,
		&api.FunctionMetadataUpdateParams{}, body)
	if err != nil {
		return nil, fmt.Errorf("configure: %w", err)
	}
	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return nil, fmt.Errorf("configure: %w", err)
	}
	return changed, nil
}

func applySchedule(ctx context.Context, client *api.NotteClient, functionID, cron string, variables map[string]any) error {
	vars := map[string]interface{}{}
	for k, v := range variables {
		vars[k] = v
	}
	resp, err := client.Client().FunctionScheduleSetWithResponse(ctx, functionID,
		&api.FunctionScheduleSetParams{},
		api.FunctionScheduleSetJSONRequestBody{Cron: cron, Variables: &vars})
	if err != nil {
		return err
	}
	return HandleAPIResponse(resp.HTTPResponse, resp.Body)
}
