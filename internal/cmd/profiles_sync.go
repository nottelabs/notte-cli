package cmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/browser"
	"github.com/nottelabs/notte-cli/internal/telemetry"
)

var (
	syncBrowser       string
	syncChromeProfile string
	syncDomains       []string
	syncMode          string
	syncProfileName   string
	syncCDPURL        string
)

var profilesSyncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Sync local browser cookies, web storage and X Chat keys into a Notte profile",
	Long: "Read cookies and localStorage from a local Firefox, Chrome, Brave, Edge, Chromium, Arc or\n" +
		"Helium profile and upload them into a Notte cloud profile, so remote sessions\n" +
		"and agents start already logged in. Arc and Helium are supported on macOS only.\n\n" +
		"Browser state is read from a private copy of the browser's files on this machine; cookies are\n" +
		"decrypted locally. Nothing leaves your computer until you confirm the upload,\n" +
		"and with --domain you choose exactly which sites are included.\n\n" +
		"With --cdp-url, read a running Chromium browser, including sessionStorage.\n\n" +
		"From Chromium browsers, X Chat's key file is included, so cloud sessions open X Chat\n" +
		"without its PIN. IndexedDB, other site files, partitioned storage and device-bound\n" +
		"credentials are not transferred.\n\n" +
		"With --profile-id, state goes into an existing profile; without it a new\n" +
		"profile is created and its id is printed for you to reuse next time.",
	Args: cobra.NoArgs,
	RunE: runProfilesSync,
}

func init() {
	profilesCmd.AddCommand(profilesSyncCmd)
	profilesSyncCmd.Flags().StringVar(&profileID, "profile-id", "", "Existing Notte profile to sync into (creates a new one if omitted)")
	profilesSyncCmd.Flags().StringVar(&syncBrowser, "browser", "", "Browser to read from (firefox, chrome, brave, edge, chromium, arc, helium)")
	profilesSyncCmd.Flags().StringVar(&syncChromeProfile, "local-profile", "", "Local browser profile, by name or directory (prompts if there is more than one)")
	profilesSyncCmd.Flags().StringSliceVar(&syncDomains, "domain", nil, "Only sync state for these domains and their subdomains (repeatable)")
	profilesSyncCmd.Flags().StringVar(&syncMode, "mode", "replace", "Replace captured state or append/update its keys")
	profilesSyncCmd.Flags().StringVar(&syncProfileName, "name", "", "Name for the new profile when --profile-id is omitted")
	profilesSyncCmd.Flags().StringVar(&syncCDPURL, "cdp-url", "", "Read live Chromium cookies, localStorage and sessionStorage from a debugger HTTP origin or page WebSocket URL")
	profilesSyncCmd.MarkFlagsMutuallyExclusive("cdp-url", "browser")
	profilesSyncCmd.MarkFlagsMutuallyExclusive("cdp-url", "local-profile")
}

func runProfilesSync(cmd *cobra.Command, args []string) error {
	if syncCDPURL == "" && !browser.SupportedPlatform() {
		return fmt.Errorf("syncing cookies from a local browser is supported on macOS and Linux only")
	}
	if syncMode != "replace" && syncMode != "append" {
		return errUsage("invalid --mode %q: expected \"replace\" or \"append\"", syncMode)
	}
	// An explicit --domain that normalizes to nothing (e.g. \".\" or a blank)
	// must be rejected rather than silently treated as "all domains", which
	// would upload every cookie under --yes.
	if err := browser.ValidateDomains(syncDomains); err != nil {
		return err
	}

	readCtx, readCancel := GetContextWithTimeout(cmd.Context())
	defer readCancel()
	var result browser.State
	var err error
	label := "Live browser"
	if syncCDPURL != "" {
		telemetry.SetTag("browser", "cdp")
		result, err = browser.ReadCDPState(readCtx, syncCDPURL, syncDomains)
	} else {
		if b, ok := browser.BrowserByID(syncBrowser); ok {
			telemetry.SetTag("browser", b.ID)
		}
		profile, resolveErr := resolveLocalProfile()
		if resolveErr != nil {
			return resolveErr
		}
		telemetry.SetTag("browser", profile.Browser.ID)
		label = fmt.Sprintf("%s - %s", profile.Browser.DisplayName, profile.Name)
		PrintInfo(fmt.Sprintf("Reading browser state from %s ...", label))
		result, err = profile.ReadState(syncDomains)
	}
	if err != nil {
		return err
	}
	if len(result.Cookies) == 0 && storageItems(result.LocalStorage) == 0 && storageItems(result.SessionStorage) == 0 && opfsFiles(result.OPFS) == 0 {
		return fmt.Errorf("no cookies or web storage found for the selected sites")
	}
	cookies := toAPICookies(result.Cookies)
	useStateImport := needsStateImport(result, syncDomains, syncCDPURL != "")
	stateRequest := buildStateUpload(result, cookies, syncDomains, syncMode, syncCDPURL != "")
	if useStateImport {
		if err := stateRequest.Validate(); err != nil {
			return err
		}
	}
	printCookieSummary(browser.ReadResult{Cookies: result.Cookies}, cookies)
	printStorageSummary(result)
	if files := opfsFiles(result.OPFS); files > 0 {
		PrintInfo(fmt.Sprintf("X Chat: %d key file(s) included.", files))
	}
	if result.OPFSSkipped > 0 {
		PrintInfo(fmt.Sprintf("X Chat: %d key file(s) over %d MiB were left out.", result.OPFSSkipped, browser.MaxOPFSFileBytes/(1024*1024)))
	}
	if syncCDPURL == "" {
		PrintInfo("Disk sync does not include in-memory sessionStorage; use --cdp-url for live tab state.")
	}
	PrintInfo("IndexedDB, other site files, partitioned storage and device-bound credentials are not transferred.")

	// Decide where the cookies will go and confirm before touching the network,
	// so a decline (or a dry run) never creates anything.
	newName := ""
	target := profileID
	if target == "" {
		newName = syncProfileName
		if newName == "" {
			newName = label
		}
		target = fmt.Sprintf("a new profile named %q", newName)
	}
	if !confirmStateSync(len(cookies), len(result.LocalStorage), len(result.SessionStorage), opfsFiles(result.OPFS), target) {
		return PrintResult("Cancelled.", map[string]any{"cancelled": true})
	}
	readCancel()
	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	client, err := GetClient()
	if err != nil {
		return err
	}
	// Cookie-only uploads also contain credentials and must refuse redirects.
	client.HTTPClient().CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

	targetID := profileID
	created := false
	if targetID == "" {
		id, err := createProfile(ctx, client, newName)
		if err != nil {
			return err
		}
		targetID = id
		created = true
	}

	if useStateImport {
		response, status, importErr := client.ProfileStateSetWithResponse(ctx, targetID, stateRequest)
		if importErr != nil {
			if created && status >= 400 && status < 500 {
				_, _ = client.Client().ProfileDeleteWithResponse(ctx, targetID, &api.ProfileDeleteParams{})
			}
			return fmt.Errorf("profile %s: %w", targetID, importErr)
		}
		return printDone(fmt.Sprintf("Synced browser state into profile %s (%d cookies, %d localStorage origins, %d sessionStorage origins)", targetID, response.CookiesCount, response.LocalStorageOrigins, response.SessionStorageOrigins), map[string]any{"profile_id": targetID, "created": created, "synced": len(cookies), "cookies_count": response.CookiesCount, "local_storage_origins": response.LocalStorageOrigins, "session_storage_origins": response.SessionStorageOrigins, "mode": syncMode}, "notte sessions start --profile-id "+targetID)
	}
	mode := api.ProfileCookiesImportRequestMode(syncMode)
	// The cookies are already normalized to the Playwright shape (string
	// sameSite, Unix-seconds expiry) in toAPICookies, so we declare that shape
	// rather than "chrome": the server cannot convert Chrome's raw integer
	// sameSite or WebKit timestamps, and must be told what it is actually given.
	format := api.ProfileCookiesImportRequestSourceFormatPlaywright
	body := api.ProfileCookiesImportRequest{
		Cookies:      cookies,
		Mode:         &mode,
		SourceFormat: &format,
	}

	resp, err := client.Client().ProfileCookiesSetWithResponse(ctx, targetID, &api.ProfileCookiesSetParams{}, body)
	if err != nil {
		return fmt.Errorf("cookie import could not be confirmed; inspect profile %s before retrying", targetID)
	}
	if resp.StatusCode() != http.StatusOK {
		if created && resp.StatusCode() >= 400 && resp.StatusCode() < 500 {
			_, _ = client.Client().ProfileDeleteWithResponse(ctx, targetID, &api.ProfileDeleteParams{})
		}
		return fmt.Errorf("cookie import failed (HTTP %d); browser values were not printed", resp.StatusCode())
	}
	if resp.JSON200 == nil || !resp.JSON200.Success {
		return fmt.Errorf("cookie import returned an invalid confirmation for profile %s", targetID)
	}

	if IsJSONOutput() {
		out := map[string]any{
			"profile_id": targetID,
			"created":    created,
			"synced":     len(cookies),
		}
		if resp.JSON200 != nil {
			out["cookies_count"] = resp.JSON200.CookiesCount
			out["mode"] = resp.JSON200.Mode
		}
		return render(out)
	}

	printSyncSuccess(targetID, len(cookies), resp.JSON200)
	return nil
}

func needsStateImport(state browser.State, domains []string, live bool) bool {
	return storageItems(state.LocalStorage) > 0 || storageItems(state.SessionStorage) > 0 || opfsFiles(state.OPFS) > 0 || len(domains) > 0 || live
}

func opfsFiles(opfs map[string][]browser.OPFSFile) int {
	count := 0
	for _, files := range opfs {
		count += len(files)
	}
	return count
}

func buildStateUpload(state browser.State, cookies []api.Cookie, domains []string, mode string, live bool) api.BrowserStateUploadRequest {
	if cookies == nil {
		cookies = []api.Cookie{}
	}
	if state.LocalStorage == nil {
		state.LocalStorage = map[string]map[string]string{}
	}
	request := api.BrowserStateUploadRequest{Cookies: cookies, LocalStorage: state.LocalStorage, Domains: domains, Mode: mode}
	if len(state.OPFS) > 0 {
		request.OPFS = map[string][]api.OPFSFileUpload{}
		for origin, files := range state.OPFS {
			uploads := make([]api.OPFSFileUpload, len(files))
			for i, file := range files {
				uploads[i] = api.OPFSFileUpload{Path: file.Path, Size: file.Size, GzipBase64: file.GzipBase64}
			}
			request.OPFS[origin] = uploads
		}
	}
	if live {
		if state.SessionStorage == nil {
			state.SessionStorage = map[string]map[string]string{}
		}
		request.SessionStorage = &state.SessionStorage
		request.StorageScope = "origins"
	}
	return request
}

func storageItems(storage map[string]map[string]string) int {
	count := 0
	for _, values := range storage {
		count += len(values)
	}
	return count
}

func confirmStateSync(cookies, local, session, keyFiles int, target string) bool {
	if skipConfirmation {
		return true
	}
	_, _ = fmt.Fprintf(os.Stderr, "Upload %d cookies, %d localStorage origins, %d sessionStorage origins and %d X Chat key files into %s in mode %q? [y/N]: ", cookies, local, session, keyFiles, target, syncMode)
	reader := bufio.NewReader(os.Stdin)
	answer, err := reader.ReadString('\n')
	return (err == nil || err == io.EOF) && (strings.EqualFold(strings.TrimSpace(answer), "y") || strings.EqualFold(strings.TrimSpace(answer), "yes"))
}

// resolveLocalProfile picks which local browser profile to read, from flags or
// by prompting when the choice is ambiguous.
func resolveLocalProfile() (browser.Profile, error) {
	var candidates []browser.Profile
	if syncBrowser != "" {
		b, ok := browser.BrowserByID(syncBrowser)
		if !ok {
			return browser.Profile{}, errUsage("unknown browser %q: supported browsers are firefox, chrome, brave, edge, chromium, arc, helium", syncBrowser)
		}
		// Check the platform first, so a macOS-only browser on Linux says so
		// rather than claiming it is not installed.
		if err := b.CheckPlatform(); err != nil {
			return browser.Profile{}, err
		}
		if !b.Installed() {
			return browser.Profile{}, fmt.Errorf("%s does not appear to be installed", b.DisplayName)
		}
		profiles, err := b.Profiles()
		if err != nil {
			return browser.Profile{}, err
		}
		candidates = profiles
	} else {
		candidates = browser.InstalledProfiles()
	}

	if len(candidates) == 0 {
		return browser.Profile{}, fmt.Errorf("no supported browser profiles found on this machine")
	}

	if syncChromeProfile != "" {
		matched := filterByProfileName(candidates, syncChromeProfile)
		switch len(matched) {
		case 0:
			return browser.Profile{}, fmt.Errorf("no local profile matches %q", syncChromeProfile)
		case 1:
			return matched[0], nil
		default:
			return browser.Profile{}, errUsage("%q matches more than one profile; also pass --browser to disambiguate", syncChromeProfile)
		}
	}

	if len(candidates) == 1 {
		return candidates[0], nil
	}
	return pickProfile(candidates)
}

func filterByProfileName(profiles []browser.Profile, query string) []browser.Profile {
	q := strings.ToLower(query)
	var matched []browser.Profile
	for _, p := range profiles {
		if strings.ToLower(p.Dir) == q || strings.ToLower(p.Name) == q {
			matched = append(matched, p)
		}
	}
	return matched
}

// pickProfile shows a numbered list and reads a choice. It requires an
// interactive terminal; in a non-interactive context it tells the caller how to
// choose explicitly instead of guessing.
func pickProfile(profiles []browser.Profile) (browser.Profile, error) {
	if skipConfirmation || !term.IsTerminal(int(os.Stdin.Fd())) {
		return browser.Profile{}, errUsage("more than one browser profile found; pass --browser and --local-profile to choose one")
	}
	return pickProfileWithIO(os.Stdin, os.Stderr, profiles)
}

func pickProfileWithIO(in io.Reader, out io.Writer, profiles []browser.Profile) (browser.Profile, error) {
	_, _ = fmt.Fprintln(out, "Which browser profile do you want to sync?")
	for i, p := range profiles {
		label := fmt.Sprintf("%s - %s", p.Browser.DisplayName, p.Name)
		if p.Email != "" {
			label += fmt.Sprintf(" (%s)", p.Email)
		}
		_, _ = fmt.Fprintf(out, "  %d) %s\n", i+1, label)
	}
	_, _ = fmt.Fprintf(out, "Enter a number [1-%d]: ", len(profiles))

	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return browser.Profile{}, fmt.Errorf("failed to read choice: %w", err)
	}
	choice, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || choice < 1 || choice > len(profiles) {
		return browser.Profile{}, fmt.Errorf("invalid choice")
	}
	return profiles[choice-1], nil
}

func toAPICookies(cookies []browser.Cookie) []api.Cookie {
	out := make([]api.Cookie, 0, len(cookies))
	for _, c := range cookies {
		secure := c.Secure
		item := api.Cookie{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     c.Path,
			HttpOnly: c.HTTPOnly,
			Secure:   &secure,
		}
		if c.SameSite != "" {
			ss := c.SameSite
			item.SameSite = &ss
		}
		if c.Session {
			session := true
			item.Session = &session
		} else if c.Expires > 0 {
			exp := float32(c.Expires)
			item.Expires = &exp
			item.ExpirationDate = &exp
		}
		out = append(out, item)
	}
	return out
}

// domainCounts returns the per-domain cookie counts, sorted by domain, without
// ever exposing a cookie value.
func domainCounts(cookies []api.Cookie) []struct {
	Domain string
	Count  int
} {
	counts := map[string]int{}
	for _, c := range cookies {
		d := strings.TrimPrefix(strings.ToLower(c.Domain), ".")
		counts[d]++
	}
	domains := make([]string, 0, len(counts))
	for d := range counts {
		domains = append(domains, d)
	}
	sort.Strings(domains)

	out := make([]struct {
		Domain string
		Count  int
	}, 0, len(domains))
	for _, d := range domains {
		out = append(out, struct {
			Domain string
			Count  int
		}{d, counts[d]})
	}
	return out
}

func printCookieSummary(result browser.ReadResult, cookies []api.Cookie) {
	if IsJSONOutput() {
		return
	}
	counts := domainCounts(cookies)
	PrintInfo(fmt.Sprintf("Found %d cookies across %d domains:", len(cookies), len(counts)))
	shown := counts
	const maxShown = 12
	if len(shown) > maxShown {
		shown = shown[:maxShown]
	}
	for _, c := range shown {
		PrintInfo(fmt.Sprintf("  %-32s %d", c.Domain, c.Count))
	}
	if len(counts) > len(shown) {
		PrintInfo(fmt.Sprintf("  ... and %d more domains", len(counts)-len(shown)))
	}
	if result.DecryptFailures > 0 {
		PrintInfo(fmt.Sprintf("(%d cookies could not be decrypted and were skipped)", result.DecryptFailures))
	}
}

// storageOriginKinds returns each origin whose web storage or key files the
// upload replaces in the profile, sorted, with what it holds for it.
func storageOriginKinds(state browser.State) []struct {
	Origin string
	Kinds  string
} {
	kinds := map[string][]string{}
	for _, part := range []struct {
		name    string
		origins []string
	}{
		{"localStorage", slices.Collect(maps.Keys(state.LocalStorage))},
		{"sessionStorage", slices.Collect(maps.Keys(state.SessionStorage))},
		{"X Chat key files", slices.Collect(maps.Keys(state.OPFS))},
	} {
		for _, origin := range part.origins {
			kinds[origin] = append(kinds[origin], part.name)
		}
	}
	origins := slices.Sorted(maps.Keys(kinds))
	out := make([]struct {
		Origin string
		Kinds  string
	}, 0, len(origins))
	for _, origin := range origins {
		out = append(out, struct {
			Origin string
			Kinds  string
		}{origin, strings.Join(kinds[origin], ", ")})
	}
	return out
}

// printStorageSummary names the origins whose saved web storage the upload
// replaces, so the user sees which sites it touches before confirming.
func printStorageSummary(state browser.State) {
	PrintInfo(fmt.Sprintf("Web storage: %d localStorage origins, %d sessionStorage origins.", len(state.LocalStorage), len(state.SessionStorage)))
	if IsJSONOutput() {
		return
	}
	origins := storageOriginKinds(state)
	const maxShown = 12
	for i, origin := range origins {
		if i == maxShown {
			PrintInfo(fmt.Sprintf("  ... and %d more origins", len(origins)-maxShown))
			break
		}
		PrintInfo(fmt.Sprintf("  %-40s %s", origin.Origin, origin.Kinds))
	}
}

// createProfile creates a new empty Notte profile and returns its id.
func createProfile(ctx context.Context, client *api.NotteClient, name string) (string, error) {
	resp, err := client.Client().ProfileCreateWithResponse(ctx, &api.ProfileCreateParams{}, api.ProfileCreateRequest{Name: &name})
	if err != nil {
		return "", fmt.Errorf("API request failed: %w", err)
	}
	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return "", err
	}
	if resp.JSON200 == nil {
		return "", fmt.Errorf("profile creation returned no profile")
	}
	return resp.JSON200.ProfileId, nil
}

func confirmSyncWithIO(in io.Reader, out io.Writer, cookieCount int, target string) bool {
	_, _ = fmt.Fprintf(out, "Upload %d cookies into %s in mode %q? [y/N]: ", cookieCount, target, syncMode)

	reader := bufio.NewReader(in)
	response, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return false
	}
	response = strings.TrimSpace(strings.ToLower(response))
	return response == "y" || response == "yes"
}

func printSyncSuccess(profileID string, synced int, resp *api.ProfileCookiesImportResponse) {
	total := synced
	if resp != nil {
		total = resp.CookiesCount
	}
	fmt.Printf("Synced %d cookies into profile %s (%d cookies total)\n", synced, profileID, total)
	fmt.Printf("Run notte profiles sync --profile-id %s again whenever your local login changes.\n", profileID)
	if text := textFormatter(); text != nil {
		printHint(text, "notte sessions start --profile-id "+profileID)
	}
}
