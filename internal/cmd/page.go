package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/credentials"
	"github.com/nottelabs/notte-cli/internal/output"
)

// Page command flags
var (
	// click flags
	pageClickTimeout int
	pageClickEnter   bool

	// fill flags
	pageFillClear      bool
	pageFillEnter      bool
	pageFillVaultField string

	// check flags
	pageCheckValue bool

	// upload flags
	pageUploadFile string

	// complete flags
	pageCompleteSuccess bool

	// form-fill flags
	pageFormFillData string

	// screenshot flags
	pageScreenshotOutput string

	// pointer flags
	pageMouseClickButton string
	pageMouseClickCount  int
	pageMouseMoveFromX   float64
	pageMouseMoveFromY   float64
	pageMouseMoveSteps   int
	pageDragSteps        int
	pageDragButton       string
	pageDragHoldMs       int
)

// printExecuteResponse formats execute response output.
// In JSON mode, returns the full response. In text mode, prints
// only the message and data fields, hiding the Session field.
func printExecuteResponse(resp *api.ApiExecutionResponse) error {
	// JSON mode: return full response
	if IsJSONOutput() {
		return render(resp)
	}

	if !resp.Success {
		return executionFailureError(resp.ExceptionDetail, resp.Exception, resp.Message)
	}

	// Print message
	fmt.Println(output.StripControls(resp.Message))

	// Print data if non-nil
	if resp.Data != nil {
		return render(resp.Data)
	}
	return nil
}

// idPattern matches element IDs: single letter (I, B, L, F, O, M) followed by digits
// Examples: B1, I5, L10, F2, O3, M1
var idPattern = regexp.MustCompile(`^[IBLMFO]\d+$`)

// parseSelector returns (id, selector, error) based on pattern matching
// B3 or @B3 -> element ID (id: "B3")
// #btn or any other string -> CSS selector (selector: "#btn")
func parseSelector(arg string) (string, string, error) {
	if arg == "" {
		return "", "", errUsage("selector cannot be empty")
	}

	// Support legacy @-prefix format for backwards compatibility
	if strings.HasPrefix(arg, "@") {
		id := strings.TrimPrefix(arg, "@")
		if id == "" {
			return "", "", errUsage("element ID cannot be empty (use @id format)")
		}
		return id, "", nil
	}

	// Auto-detect ID format: single letter [IBLMFO] followed by digits
	if idPattern.MatchString(arg) {
		return arg, "", nil
	}

	// Otherwise treat as CSS selector
	return "", arg, nil
}

// executePageAction builds JSON and calls the PageExecute API
func executePageAction(cmd *cobra.Command, action map[string]any) error {
	if err := RequireSessionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	actionJSON, err := json.Marshal(action)
	if err != nil {
		return fmt.Errorf("failed to marshal action: %w", err)
	}

	params := &api.PageExecuteParams{}
	resp, err := client.Client().PageExecuteWithBodyWithResponse(ctx, sessionID, params, "application/json", bytes.NewReader(actionJSON))
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return printExecuteResponse(resp.JSON200)
}

var pageCmd = &cobra.Command{
	Use:   "page",
	Short: "Execute page actions (syntactic sugar for sessions execute)",
	Long: `Execute page actions with a simplified command interface.

Use:
  notte page click "#btn"
  notte page click B3         # element ID (auto-detected)
  notte page click @B3        # @-prefix also works (legacy)
  notte page fill I1 "hello"
  notte page goto "https://example.com"`,
}

// Element Actions (selector-based)

var pageClickCmd = &cobra.Command{
	Use:   "click <id|selector>",
	Short: "Click an element",
	Args:  cobra.ExactArgs(1),
	RunE:  runPageClick,
}

func runPageClick(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "click"}

	id, selector, err := parseSelector(args[0])
	if err != nil {
		return err
	}
	if id != "" {
		action["id"] = id
	} else {
		action["selector"] = selector
	}

	if pageClickTimeout > 0 {
		action["timeout"] = pageClickTimeout
	}
	if pageClickEnter {
		action["press_enter"] = true
	}

	return executePageAction(cmd, action)
}

var pageFillCmd = &cobra.Command{
	Use:   "fill <id|selector> [value]",
	Short: "Fill an input field with a value",
	Long: `Fill an input field with a literal value or a credential from the vault
attached to the current session.

Use --vault-field instead of a value to keep credentials out of the command:
  notte page fill "input[name=email]" --vault-field email
  notte page fill "input[name=password]" --vault-field password
  notte page fill "input[autocomplete=cc-number]" --vault-field card_number`,
	Args: cobra.RangeArgs(1, 2),
	RunE: runPageFill,
}

func resolvePageFillValue(args []string) (string, error) {
	if len(args) == 2 && pageFillVaultField != "" {
		return "", errUsage("value and --vault-field are mutually exclusive")
	}
	if len(args) == 2 {
		return args[1], nil
	}
	if pageFillVaultField == "" {
		return "", errUsage("requires a value or --vault-field")
	}
	return credentials.Sentinel(pageFillVaultField)
}

func runPageFill(cmd *cobra.Command, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return fmt.Errorf("accepts 1 or 2 arg(s), received %d", len(args))
	}

	action := map[string]any{"type": "fill"}

	id, selector, err := parseSelector(args[0])
	if err != nil {
		return err
	}
	if id != "" {
		action["id"] = id
	} else {
		action["selector"] = selector
	}

	value, err := resolvePageFillValue(args)
	if err != nil {
		return err
	}
	action["value"] = value

	if pageFillClear {
		action["clear"] = true
	}
	if pageFillEnter {
		action["press_enter"] = true
	}

	return executePageAction(cmd, action)
}

var pageCheckCmd = &cobra.Command{
	Use:   "check <id|selector>",
	Short: "Check or uncheck a checkbox",
	Args:  cobra.ExactArgs(1),
	RunE:  runPageCheck,
}

func runPageCheck(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "check"}

	id, selector, err := parseSelector(args[0])
	if err != nil {
		return err
	}
	if id != "" {
		action["id"] = id
	} else {
		action["selector"] = selector
	}

	action["value"] = pageCheckValue

	return executePageAction(cmd, action)
}

var pageSelectCmd = &cobra.Command{
	Use:   "select <id|selector> <value>",
	Short: "Select a dropdown option",
	Args:  cobra.ExactArgs(2),
	RunE:  runPageSelect,
}

func runPageSelect(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "select_dropdown_option"}

	id, selector, err := parseSelector(args[0])
	if err != nil {
		return err
	}
	if id != "" {
		action["id"] = id
	} else {
		action["selector"] = selector
	}

	action["value"] = args[1]

	return executePageAction(cmd, action)
}

var pageDownloadCmd = &cobra.Command{
	Use:   "download <id|selector>",
	Short: "Download a file by clicking an element",
	Args:  cobra.ExactArgs(1),
	RunE:  runPageDownload,
}

func runPageDownload(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "download_file"}

	id, selector, err := parseSelector(args[0])
	if err != nil {
		return err
	}
	if id != "" {
		action["id"] = id
	} else {
		action["selector"] = selector
	}

	if err := executePageAction(cmd, action); err != nil {
		return err
	}

	if text := textFormatter(); text != nil {
		printHint(text, "notte files list")
	}
	return nil
}

var pageUploadCmd = &cobra.Command{
	Use:   "upload <id|selector> --file <path>",
	Short: "Upload a file to an input element",
	Args:  cobra.ExactArgs(1),
	RunE:  runPageUpload,
}

func runPageUpload(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "upload_file"}

	id, selector, err := parseSelector(args[0])
	if err != nil {
		return err
	}
	if id != "" {
		action["id"] = id
	} else {
		action["selector"] = selector
	}

	action["file_path"] = pageUploadFile

	return executePageAction(cmd, action)
}

// Navigation Actions

var pageGotoCmd = &cobra.Command{
	Use:   "goto <url>",
	Short: "Navigate to a URL",
	Args:  cobra.ExactArgs(1),
	RunE:  runPageGoto,
}

func runPageGoto(cmd *cobra.Command, args []string) error {
	action := map[string]any{
		"type": "goto",
		"url":  args[0],
	}
	return executePageAction(cmd, action)
}

var pageNewTabCmd = &cobra.Command{
	Use:   "new-tab <url>",
	Short: "Open a URL in a new tab",
	Args:  cobra.ExactArgs(1),
	RunE:  runPageNewTab,
}

func runPageNewTab(cmd *cobra.Command, args []string) error {
	action := map[string]any{
		"type": "goto_new_tab",
		"url":  args[0],
	}
	return executePageAction(cmd, action)
}

var pageBackCmd = &cobra.Command{
	Use:   "back",
	Short: "Go back in browser history",
	Args:  cobra.NoArgs,
	RunE:  runPageBack,
}

func runPageBack(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "go_back"}
	return executePageAction(cmd, action)
}

var pageForwardCmd = &cobra.Command{
	Use:   "forward",
	Short: "Go forward in browser history",
	Args:  cobra.NoArgs,
	RunE:  runPageForward,
}

func runPageForward(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "go_forward"}
	return executePageAction(cmd, action)
}

var pageReloadCmd = &cobra.Command{
	Use:   "reload",
	Short: "Reload the current page",
	Args:  cobra.NoArgs,
	RunE:  runPageReload,
}

func runPageReload(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "reload"}
	return executePageAction(cmd, action)
}

// Scroll Actions

var pageScrollDownCmd = &cobra.Command{
	Use:   "scroll-down [amount]",
	Short: "Scroll down the page",
	Args:  cobra.MaximumNArgs(1),
	RunE:  runPageScrollDown,
}

func runPageScrollDown(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "scroll_down"}

	if len(args) > 0 {
		amount, err := strconv.Atoi(args[0])
		if err != nil {
			return fmt.Errorf("invalid scroll amount: %w", err)
		}
		action["amount"] = amount
	}

	return executePageAction(cmd, action)
}

var pageScrollUpCmd = &cobra.Command{
	Use:   "scroll-up [amount]",
	Short: "Scroll up the page",
	Args:  cobra.MaximumNArgs(1),
	RunE:  runPageScrollUp,
}

func runPageScrollUp(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "scroll_up"}

	if len(args) > 0 {
		amount, err := strconv.Atoi(args[0])
		if err != nil {
			return fmt.Errorf("invalid scroll amount: %w", err)
		}
		action["amount"] = amount
	}

	return executePageAction(cmd, action)
}

// Keyboard Actions

var pagePressCmd = &cobra.Command{
	Use:   "press <key>",
	Short: "Press a key (e.g., Enter, Escape, Tab)",
	Args:  cobra.ExactArgs(1),
	RunE:  runPagePress,
}

func runPagePress(cmd *cobra.Command, args []string) error {
	action := map[string]any{
		"type": "press_key",
		"key":  args[0],
	}
	return executePageAction(cmd, action)
}

// Pointer Actions (coordinate-based)

const pointerCoordinatesHelp = `Coordinates are CSS pixels in the viewport, origin top-left: the same scale as
the image from "notte page screenshot". Use these commands for content that has
no element ids in "notte page observe": canvas, WebGL and 3D scenes, sliders,
and other drag or hover interactions.`

var pointerButtons = []string{"left", "right", "middle"}

// parseCoordinate parses a viewport coordinate given as a positional argument.
func parseCoordinate(name, arg string) (float64, error) {
	v, err := strconv.ParseFloat(arg, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errUsage("invalid %s coordinate %q: want a number of pixels", name, arg)
	}
	if v < 0 {
		return 0, errUsage("invalid %s coordinate %v: must be >= 0", name, v)
	}
	return v, nil
}

func validatePointerButton(button string) error {
	for _, b := range pointerButtons {
		if button == b {
			return nil
		}
	}
	return errUsage("invalid --button %q: want one of %s", button, strings.Join(pointerButtons, ", "))
}

func validateIntRange(flag string, v, lo, hi int) error {
	if v < lo || v > hi {
		return errUsage("invalid --%s %d: must be between %d and %d", flag, v, lo, hi)
	}
	return nil
}

var pageMouseClickCmd = &cobra.Command{
	Use:   "mouse-click <x> <y>",
	Short: "Click at viewport coordinates",
	Long: `Click at a point in the viewport instead of on an element.

` + pointerCoordinatesHelp + `

Examples:
  notte page mouse-click 640 360
  notte page mouse-click 640 360 --button right
  notte page mouse-click 640 360 --count 2      # double-click`,
	Args: cobra.ExactArgs(2),
	RunE: runPageMouseClick,
}

func runPageMouseClick(cmd *cobra.Command, args []string) error {
	x, err := parseCoordinate("x", args[0])
	if err != nil {
		return err
	}
	y, err := parseCoordinate("y", args[1])
	if err != nil {
		return err
	}
	if err := validatePointerButton(pageMouseClickButton); err != nil {
		return err
	}
	if err := validateIntRange("count", pageMouseClickCount, 1, 3); err != nil {
		return err
	}

	action := map[string]any{
		"type":        "mouse_click",
		"x":           x,
		"y":           y,
		"button":      pageMouseClickButton,
		"click_count": pageMouseClickCount,
	}
	return executePageAction(cmd, action)
}

var pageMouseMoveCmd = &cobra.Command{
	Use:   "mouse-move <x> <y>",
	Short: "Move the pointer to viewport coordinates without pressing",
	Long: `Move the pointer to a point in the viewport without pressing a button, to
trigger hover effects. With --from-x and --from-y the pointer first jumps to
that point, then sweeps to <x> <y> in --steps moves, leaving a hover trail.

` + pointerCoordinatesHelp + `

Examples:
  notte page mouse-move 640 360
  notte page mouse-move 900 360 --from-x 300 --from-y 360 --steps 40`,
	Args: cobra.ExactArgs(2),
	RunE: runPageMouseMove,
}

func runPageMouseMove(cmd *cobra.Command, args []string) error {
	x, err := parseCoordinate("x", args[0])
	if err != nil {
		return err
	}
	y, err := parseCoordinate("y", args[1])
	if err != nil {
		return err
	}
	if err := validateIntRange("steps", pageMouseMoveSteps, 1, 200); err != nil {
		return err
	}

	action := map[string]any{
		"type":  "mouse_move",
		"x":     x,
		"y":     y,
		"steps": pageMouseMoveSteps,
	}

	fromX, fromY := cmd.Flags().Changed("from-x"), cmd.Flags().Changed("from-y")
	if fromX != fromY {
		return errUsage("--from-x and --from-y must be given together")
	}
	if fromX {
		for _, flag := range []struct {
			name  string
			value float64
		}{{"--from-x", pageMouseMoveFromX}, {"--from-y", pageMouseMoveFromY}} {
			if math.IsNaN(flag.value) || math.IsInf(flag.value, 0) || flag.value < 0 {
				return errUsage("invalid %s %v: want a number of pixels >= 0", flag.name, flag.value)
			}
		}
		action["from_x"] = pageMouseMoveFromX
		action["from_y"] = pageMouseMoveFromY
	}

	return executePageAction(cmd, action)
}

var pageDragCmd = &cobra.Command{
	Use:     "drag <from_x> <from_y> <to_x> <to_y>",
	Aliases: []string{"swipe"},
	Short:   "Press, drag and release between two viewport points",
	Long: `Press a mouse button at (<from_x>, <from_y>), optionally hold it for --hold-ms,
move to (<to_x>, <to_y>) in --steps moves, then release. Use it to swipe,
rotate a 3D scene, move a slider, or drag an object on a canvas.

` + pointerCoordinatesHelp + `

Examples:
  notte page drag 200 400 900 400                 # swipe right
  notte page swipe 640 600 640 200 --steps 50     # swipe up, slower
  notte page drag 300 300 500 300 --hold-ms 300   # press and hold, then drag`,
	Args: cobra.ExactArgs(4),
	RunE: runPageDrag,
}

func runPageDrag(cmd *cobra.Command, args []string) error {
	names := []string{"from_x", "from_y", "to_x", "to_y"}
	coords := make([]float64, len(args))
	for i, arg := range args {
		v, err := parseCoordinate(names[i], arg)
		if err != nil {
			return err
		}
		coords[i] = v
	}
	if err := validateIntRange("steps", pageDragSteps, 1, 200); err != nil {
		return err
	}
	if err := validatePointerButton(pageDragButton); err != nil {
		return err
	}
	if err := validateIntRange("hold-ms", pageDragHoldMs, 0, 5000); err != nil {
		return err
	}

	action := map[string]any{
		"type":    "mouse_drag",
		"from_x":  coords[0],
		"from_y":  coords[1],
		"to_x":    coords[2],
		"to_y":    coords[3],
		"steps":   pageDragSteps,
		"button":  pageDragButton,
		"hold_ms": pageDragHoldMs,
	}
	return executePageAction(cmd, action)
}

// Tab Management

var pageSwitchTabCmd = &cobra.Command{
	Use:   "switch-tab <index>",
	Short: "Switch to a tab by index (0-based)",
	Args:  cobra.ExactArgs(1),
	RunE:  runPageSwitchTab,
}

func runPageSwitchTab(cmd *cobra.Command, args []string) error {
	tabIndex, err := strconv.Atoi(args[0])
	if err != nil {
		return fmt.Errorf("invalid tab index: %w", err)
	}

	action := map[string]any{
		"type":      "switch_tab",
		"tab_index": tabIndex,
	}
	return executePageAction(cmd, action)
}

var pageCloseTabCmd = &cobra.Command{
	Use:   "close-tab",
	Short: "Close the current tab",
	Args:  cobra.NoArgs,
	RunE:  runPageCloseTab,
}

func runPageCloseTab(cmd *cobra.Command, args []string) error {
	action := map[string]any{"type": "close_tab"}
	return executePageAction(cmd, action)
}

// Wait/Utility

var pageWaitCmd = &cobra.Command{
	Use:   "wait <milliseconds>",
	Short: "Wait for a specified duration",
	Args:  cobra.ExactArgs(1),
	RunE:  runPageWait,
}

func runPageWait(cmd *cobra.Command, args []string) error {
	timeMs, err := strconv.Atoi(args[0])
	if err != nil {
		return fmt.Errorf("invalid time value: %w", err)
	}

	action := map[string]any{
		"type":    "wait",
		"time_ms": timeMs,
	}
	return executePageAction(cmd, action)
}

// Page State

var pageObserveCmd = &cobra.Command{
	Use:   "observe",
	Short: "Observe the current page state",
	Args:  cobra.NoArgs,
	RunE:  runSessionObserve,
}

// Data Extraction

var pageScrapeCmd = &cobra.Command{
	Use:   "scrape",
	Short: "Scrape content from the page",
	Args:  cobra.NoArgs,
	RunE:  runSessionScrape,
}

// Other Actions

var pageCaptchaSolveCmd = &cobra.Command{
	Use:   "captcha-solve <type>",
	Short: "Solve a CAPTCHA (e.g., recaptcha_v2, hcaptcha)",
	Args:  cobra.ExactArgs(1),
	RunE:  runPageCaptchaSolve,
}

func runPageCaptchaSolve(cmd *cobra.Command, args []string) error {
	action := map[string]any{
		"type":         "captcha_solve",
		"captcha_type": args[0],
	}
	return executePageAction(cmd, action)
}

var pageCompleteCmd = &cobra.Command{
	Use:   "complete <answer>",
	Short: "Mark task as complete with an answer",
	Args:  cobra.ExactArgs(1),
	RunE:  runPageComplete,
}

func runPageComplete(cmd *cobra.Command, args []string) error {
	action := map[string]any{
		"type":    "completion",
		"answer":  args[0],
		"success": pageCompleteSuccess,
	}
	return executePageAction(cmd, action)
}

var pageFormFillCmd = &cobra.Command{
	Use:   "form-fill --data <json>",
	Short: "Fill a form with JSON data",
	Args:  cobra.NoArgs,
	RunE:  runPageFormFill,
}

func runPageFormFill(cmd *cobra.Command, args []string) error {
	var formData map[string]any
	if err := json.Unmarshal([]byte(pageFormFillData), &formData); err != nil {
		return fmt.Errorf("invalid JSON data: %w", err)
	}

	// Validate keys against generated enum from OpenAPI spec
	keys := make([]string, 0, len(formData))
	for key := range formData {
		keys = append(keys, key)
	}
	if err := api.ValidateFormFillActionKeys(keys); err != nil {
		return err
	}

	action := map[string]any{
		"type":  "form_fill",
		"value": formData,
	}
	return executePageAction(cmd, action)
}

var pageScreenshotCmd = &cobra.Command{
	Use:   "screenshot [output]",
	Short: "Take a screenshot of the current page",
	Long: `Take a screenshot of the current page and save it as a JPEG file.

By default, saves to a temporary directory. Optionally provide a path to save to a specific location.

Examples:
  notte page screenshot                    # saves to tmp directory
  notte page screenshot screenshot.jpg     # saves to specified path
  notte page screenshot --path out.jpg     # saves to specified path (alt syntax)`,
	Args: cobra.MaximumNArgs(1),
	RunE: runPageScreenshot,
}

func runPageScreenshot(cmd *cobra.Command, args []string) error {
	if err := RequireSessionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	// Construct the URL manually since this endpoint isn't in the generated client yet
	url := fmt.Sprintf("%s/sessions/%s/page/screenshot", client.BaseURL(), sessionID)

	// Create the POST request
	req, err := http.NewRequestWithContext(ctx, "POST", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	// Execute the request through the client's HTTP client (which has auth and retry)
	resp, err := client.HTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Check response status
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		if err := HandleAPIResponse(resp, body); err != nil {
			return err
		}
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	// Read the image data
	imageData, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response body: %w", err)
	}

	// Determine output path
	outputPath := pageScreenshotOutput
	if len(args) > 0 {
		outputPath = args[0]
	}

	if outputPath == "" {
		// Default to a new private file in the temp directory.
		outputPath, err = writePrivateTempFile("notte-screenshot-*.jpg", imageData)
		if err != nil {
			return fmt.Errorf("failed to write screenshot: %w", err)
		}
		return PrintResult(fmt.Sprintf("Screenshot saved: %s", outputPath), map[string]any{
			"path":    outputPath,
			"session": sessionID,
			"success": true,
		})
	}

	// Clean the path to resolve any ".." components
	outputPath = filepath.Clean(outputPath)

	// Create directory if it doesn't exist
	dir := filepath.Dir(outputPath)
	if dir != "." && dir != "/" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("failed to create directory: %w", err)
		}
	}

	// Write the file
	err = os.WriteFile(outputPath, imageData, 0o644)
	if err != nil {
		return fmt.Errorf("failed to write screenshot: %w", err)
	}

	return PrintResult(fmt.Sprintf("Screenshot saved: %s", outputPath), map[string]any{
		"path":    outputPath,
		"session": sessionID,
		"success": true,
	})
}

var pageEvalJsCmd = &cobra.Command{
	Use:   "eval-js <code>",
	Short: "Evaluate JavaScript code on the page",
	Long: `Evaluate JavaScript code on the current page and return the result.

The JavaScript code is executed in the context of the page's main frame.

The evaluated value is printed alone on stdout (objects and arrays as JSON, a JS
null as "null"), so it pipes straight into jq or a shell variable; the status
line goes to stderr. Terminal control sequences in the value are removed, as
the page wrote it; use -o json for the full execution result, byte for byte.

Examples:
  notte page eval-js "document.title"
  notte page eval-js "window.location.href"
  notte page eval-js "document.querySelectorAll('a').length"
  notte page eval-js "JSON.stringify([...document.links].map(a => a.href))" | jq length`,
	Args: cobra.ExactArgs(1),
	RunE: runPageEvalJs,
}

func runPageEvalJs(cmd *cobra.Command, args []string) error {
	if err := RequireSessionID(); err != nil {
		return err
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	action := map[string]any{
		"type": "evaluate_js",
		"code": args[0],
	}
	actionJSON, err := json.Marshal(action)
	if err != nil {
		return fmt.Errorf("failed to marshal action: %w", err)
	}

	params := &api.PageExecuteParams{}
	resp, err := client.Client().PageExecuteWithBodyWithResponse(ctx, sessionID, params, "application/json", bytes.NewReader(actionJSON))
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	// Custom output formatting for eval-js
	result := resp.JSON200
	if IsJSONOutput() {
		return render(result)
	}

	if !result.Success {
		return executionFailureError(result.ExceptionDetail, result.Exception, result.Message)
	}

	// The evaluated value is the point of the command, so print it bare: it pipes
	// into jq or a shell variable without post-processing, and a JS value that is
	// legitimately empty still prints an (empty) line instead of vanishing behind
	// a success banner. The status line goes to stderr so stdout stays the value.
	// The value comes from the page, so terminal controls are stripped from it
	// even when piped, as scrape text is; -o json has it byte for byte.
	_, _ = fmt.Fprintln(os.Stderr, output.StripControls(result.Message))
	if result.Data != nil {
		fmt.Println(output.StripControls(result.Data.Markdown))
	}
	return nil
}

func init() {
	rootCmd.AddCommand(pageCmd)

	// Add all subcommands
	pageCmd.AddCommand(pageClickCmd)
	pageCmd.AddCommand(pageFillCmd)
	pageCmd.AddCommand(pageCheckCmd)
	pageCmd.AddCommand(pageSelectCmd)
	pageCmd.AddCommand(pageDownloadCmd)
	pageCmd.AddCommand(pageUploadCmd)
	pageCmd.AddCommand(pageGotoCmd)
	pageCmd.AddCommand(pageNewTabCmd)
	pageCmd.AddCommand(pageBackCmd)
	pageCmd.AddCommand(pageForwardCmd)
	pageCmd.AddCommand(pageReloadCmd)
	pageCmd.AddCommand(pageScrollDownCmd)
	pageCmd.AddCommand(pageScrollUpCmd)
	pageCmd.AddCommand(pagePressCmd)
	pageCmd.AddCommand(pageMouseClickCmd)
	pageCmd.AddCommand(pageMouseMoveCmd)
	pageCmd.AddCommand(pageDragCmd)
	pageCmd.AddCommand(pageSwitchTabCmd)
	pageCmd.AddCommand(pageCloseTabCmd)
	pageCmd.AddCommand(pageWaitCmd)
	pageCmd.AddCommand(pageObserveCmd)
	pageCmd.AddCommand(pageScrapeCmd)
	pageCmd.AddCommand(pageCaptchaSolveCmd)
	pageCmd.AddCommand(pageCompleteCmd)
	pageCmd.AddCommand(pageFormFillCmd)
	pageCmd.AddCommand(pageScreenshotCmd)
	pageCmd.AddCommand(pageEvalJsCmd)

	// Add --session-id flag to parent command (inherited by all subcommands)
	pageCmd.PersistentFlags().StringVar(&sessionID, "session-id", "", "Session ID (uses current session if not specified)")

	// click flags
	pageClickCmd.Flags().IntVar(&pageClickTimeout, "timeout", 0, "Timeout in milliseconds")
	pageClickCmd.Flags().BoolVar(&pageClickEnter, "enter", false, "Press Enter after clicking")

	// fill flags
	pageFillCmd.Flags().BoolVar(&pageFillClear, "clear", false, "Clear the field before filling")
	pageFillCmd.Flags().BoolVar(&pageFillEnter, "enter", false, "Press Enter after filling")
	pageFillCmd.Flags().StringVar(&pageFillVaultField, "vault-field", "", "Fill from the session vault ("+strings.Join(credentials.Fields(), ", ")+")")
	_ = pageFillCmd.RegisterFlagCompletionFunc("vault-field", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return credentials.Fields(), cobra.ShellCompDirectiveNoFileComp
	})

	// check flags
	pageCheckCmd.Flags().BoolVar(&pageCheckValue, "value", true, "Check (true) or uncheck (false)")

	// upload flags
	pageUploadCmd.Flags().StringVar(&pageUploadFile, "file", "", "Path to the file to upload (required)")
	_ = pageUploadCmd.MarkFlagRequired("file")

	// scrape flags
	pageScrapeCmd.Flags().StringVar(&sessionScrapeInstructions, "instructions", "", "Extraction instructions")
	pageScrapeCmd.Flags().BoolVar(&sessionScrapeOnlyMain, "only-main-content", false, "Only scrape main content")

	// complete flags
	pageCompleteCmd.Flags().BoolVar(&pageCompleteSuccess, "success", true, "Whether the completion was successful")

	// form-fill flags
	pageFormFillCmd.Flags().StringVar(&pageFormFillData, "data", "", "JSON object with form field values (required)")
	_ = pageFormFillCmd.MarkFlagRequired("data")

	// screenshot flags
	pageScreenshotCmd.Flags().StringVar(&pageScreenshotOutput, "path", "", "Output path for the screenshot (defaults to temp directory)")

	// pointer flags
	pageMouseClickCmd.Flags().StringVar(&pageMouseClickButton, "button", "left", "Mouse button: left, right or middle")
	pageMouseClickCmd.Flags().IntVar(&pageMouseClickCount, "count", 1, "Number of clicks, 1-3 (2 = double-click)")
	pageMouseMoveCmd.Flags().Float64Var(&pageMouseMoveFromX, "from-x", 0, "Start x of a sweep (requires --from-y)")
	pageMouseMoveCmd.Flags().Float64Var(&pageMouseMoveFromY, "from-y", 0, "Start y of a sweep (requires --from-x)")
	pageMouseMoveCmd.Flags().IntVar(&pageMouseMoveSteps, "steps", 25, "Number of intermediate moves, 1-200")
	pageDragCmd.Flags().IntVar(&pageDragSteps, "steps", 25, "Number of intermediate moves, 1-200 (more = slower, smoother)")
	pageDragCmd.Flags().StringVar(&pageDragButton, "button", "left", "Mouse button: left, right or middle")
	pageDragCmd.Flags().IntVar(&pageDragHoldMs, "hold-ms", 0, "Milliseconds to hold the button before moving, 0-5000")
	for _, c := range []*cobra.Command{pageMouseClickCmd, pageDragCmd} {
		_ = c.RegisterFlagCompletionFunc("button", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
			return pointerButtons, cobra.ShellCompDirectiveNoFileComp
		})
	}
}
