package cmd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// printSites lists every function in this package that writes to the
// terminal itself (fmt.Print*, fmt.Fprint*, io.WriteString), with how many
// such calls it makes and why what they print is safe. Text from the API, a
// page or a message sender must not reach the terminal with its control
// characters: print it through render() (which strips every string of a
// response), output.Sanitize, output.StripControls or PrintInfo/PrintResult
// (which strip their message). When this test fails, check the new call,
// then add or update its entry.
var printSites = map[string]struct {
	calls  int
	reason string
}{
	"confirm.go ConfirmActionWithIO":                {1, "resource name and the ID the user passed"},
	"confirm.go ConfirmStopWithIO":                  {1, "resource name and the ID the user passed"},
	"function_git.go viewFunctionPullRequest":       {1, "pull request number and the user's function ID; the rest goes through output.Sanitize"},
	"function_run.go startAndWaitFunction":          {1, "run and function IDs, then a fixed hint"},
	"function_run.go startFunction":                 {1, "run ID and a fixed hint"},
	"function_run.go waitFunction":                  {1, "log lines through output.StripControls"},
	"function_schedules.go warnAboutScheduleInputs": {1, "schedule IDs, cron and variable names through output.StripControls"},
	"launch_presets.go waitDiscovery":               {1, "the status through output.StripControls"},
	"observe_render.go renderObservation":           {2, "page fields through stripPageText"},
	"output_helpers.go PrintInfo":                   {2, "message through output.StripControls"},
	"output_helpers.go PrintResult":                 {1, "message through output.StripControls"},
	"output_helpers.go PrintListOrEmpty":            {1, "fixed empty-list message"},
	"output_helpers.go PrintScrapeResponse":         {7, "markdown through StripTerminalControls, JSON through displayJSON"},
	"page.go printExecuteResponse":                  {1, "message through output.StripControls"},
	"page.go runPageEvalJs":                         {2, "value and status through output.StripControls"},
	"pagination.go noteNextPage":                    {1, "page number"},
	"payments.go newPaymentCommand":                 {2, "payment mode checked to be test or live, and the idempotency key the CLI made"},
	"payments.go waitPayment":                       {1, "instructions through output.StripControls"},
	"profiles_sync.go confirmStateSync":             {1, "counts, the target profile and the mode the user chose"},
	"profiles_sync.go confirmSyncWithIO":            {1, "counts, the target profile and the mode the user chose"},
	"profiles_sync.go pickProfileWithIO":            {3, "local browser profile names, from the user's own machine"},
	"profiles_sync.go printSyncSuccess":             {2, "counts and the profile ID the user passed"},
	"render.go printDetails":                        {2, "writes into a builder; callers pass values from render(), output.Sanitize or the CLI"},
	"render.go printHint":                           {1, "a command the CLI wrote"},
	"render.go renderDone":                          {1, "a message the CLI wrote"},
	"search.go printSearchResponse":                 {3, "search text through StripTerminalControls; JSON mode through the formatter"},
	"search.go printAnswer":                         {3, "answer through displayText"},
	"search.go printResults":                        {6, "titles, URLs and snippets through displayText or StripTerminalControls"},
	"search.go printSources":                        {4, "titles, URLs and content through displayText or StripTerminalControls"},
	"sessions.go printSessionStarted":               {3, "session through output.Sanitize"},
	"sessions.go startSessions":                     {1, "count and spin-up time"},
	"sessions.go runSessionObserve":                 {1, "renderObservation strips page fields"},
	"sessions.go runSessionFunctionCode":            {1, "script through output.StripControls"},
	"sessions.go runSessionCode":                    {1, "script through output.StripControls"},
	"sessions.go runSessionSteps":                   {1, "cursor through output.StripControls"},
	"sessions_pin.go pickSession":                   {2, "session count; the table rows go through output.Sanitize"},
	"sessions_pin.go pickSessionWithArrows":         {5, "the CLI's own cursor movement, and a menu built from output.Sanitize"},
	"sessions_stop_all.go stopAllSessions":          {2, "count and a fixed message"},
	"vaults_connect.go runVaultsConnect":            {1, "fixed instructions"},
	"vaults_connect.go saveListenerTerminal":        {1, "the CLI's own screen restore sequence"},
	"views.go render":                               {1, "a cookie count and mode"},
	"views.go printSecretValue":                     {3, "raw only when not a terminal; on a terminal through output.EscapeControls, then a fixed warning"},
	"views.go viewDiscoveryCreated":                 {1, "a fixed billing note"},
	"views.go viewFunctionRun":                      {1, "result from render(), JSON through displayJSON"},
	"views.go viewEmails":                           {1, "emails from render()"},
	"views.go viewCookies":                          {1, "fixed empty-list message"},
	"views.go viewSchedules":                        {2, "fixed empty-list message; state and paused reason from render()"},
}

func TestPrintSitesAreReviewed(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			owner := name + " " + declName(decl)
			ast.Inspect(decl, func(n ast.Node) bool {
				if isPrintCall(n) {
					found[owner]++
				}
				return true
			})
		}
	}

	var problems []string
	for site, n := range found {
		if want, ok := printSites[site]; !ok || want.calls != n {
			problems = append(problems, site)
		}
	}
	for site := range printSites {
		if _, ok := found[site]; !ok {
			problems = append(problems, site+" (listed but prints nothing now)")
		}
	}
	sort.Strings(problems)
	for _, site := range problems {
		t.Errorf("print site not reviewed: %s has %d print calls, printSites lists %d. Text from the API, a page or a sender must go through render(), output.Sanitize or output.StripControls; then update printSites.",
			site, found[strings.TrimSuffix(site, " (listed but prints nothing now)")], printSites[strings.TrimSuffix(site, " (listed but prints nothing now)")].calls)
	}
}

func declName(decl ast.Decl) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		return d.Name.Name
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			if v, ok := spec.(*ast.ValueSpec); ok && len(v.Names) > 0 {
				return v.Names[0].Name
			}
		}
	}
	return "?"
}

func isPrintCall(n ast.Node) bool {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	switch pkg.Name {
	case "fmt":
		return strings.HasPrefix(sel.Sel.Name, "Print") || strings.HasPrefix(sel.Sel.Name, "Fprint")
	case "io":
		return sel.Sel.Name == "WriteString"
	}
	return false
}
