package cmd

import (
	"encoding/json"
	"fmt"
	"html"
	"os"
	"strconv"
	"strings"

	"github.com/muesli/termenv"
	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	apierrors "github.com/nottelabs/notte-cli/internal/errors"
)

var (
	searchDepth      string
	searchOutputType string

	validSearchDepths      = map[string]bool{"standard": true, "fast": true, "deep": true}
	validSearchOutputTypes = map[string]bool{"searchResults": true, "sourcedAnswer": true, "structured": true}

	// termenvOutput is shared so we don't allocate a fresh termenv.Output for
	// every colorize call (the color profile / TTY detection doesn't change
	// during a single command run).
	termenvOutput = termenv.NewOutput(os.Stdout)
)

var searchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search the web",
	Long: `Search the web via the Notte search API.

Returns either a list of search results, or an LLM-generated answer with sources,
depending on --output-type.

Examples:
  notte search "what is anthropic"
  notte search what is anthropic
  notte search "latest llm releases" --depth deep
  notte search "what is anthropic" --output-type sourcedAnswer`,
	Args: cobra.MinimumNArgs(1),
	RunE: runSearch,
}

func init() {
	rootCmd.AddCommand(searchCmd)
	searchCmd.Flags().StringVar(&searchDepth, "depth", "", "Search depth: standard, fast, or deep")
	searchCmd.Flags().StringVar(&searchOutputType, "output-type", "", "Output type: searchResults, sourcedAnswer, or structured")
}

func runSearch(cmd *cobra.Command, args []string) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		return errUsage("search query cannot be empty")
	}
	if searchDepth != "" && !validSearchDepths[searchDepth] {
		return errUsage("invalid --depth %q: must be standard, fast, or deep", searchDepth)
	}
	if searchOutputType != "" && !validSearchOutputTypes[searchOutputType] {
		return errUsage("invalid --output-type %q: must be searchResults, sourcedAnswer, or structured", searchOutputType)
	}

	client, err := GetClient()
	if err != nil {
		return err
	}

	ctx, cancel := GetContextWithTimeout(cmd.Context())
	defer cancel()

	body := api.SearchRequest{Q: query}
	if searchDepth != "" {
		body.Depth = &searchDepth
	}
	if searchOutputType != "" {
		body.OutputType = &searchOutputType
	}

	resp, err := client.Client().SearchWebWithResponse(ctx, &api.SearchWebParams{}, body)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}

	if err := HandleAPIResponse(resp.HTTPResponse, resp.Body); err != nil {
		return err
	}

	return printSearchResponse(resp.Body, query)
}

// printSearchResponse renders the raw search response body. The /search endpoint
// returns different shapes depending on outputType, so we decode loosely and
// render whichever fields are present.
func printSearchResponse(body []byte, query string) error {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		// Fall back to printing the raw body if it isn't a JSON object
		if IsJSONOutput() {
			_, _ = os.Stdout.Write(body)
			if len(body) == 0 || body[len(body)-1] != '\n' {
				fmt.Println()
			}
			return nil
		}
		fmt.Println(apierrors.StripTerminalControls(string(body)))
		return nil
	}

	if IsJSONOutput() {
		return render(parsed)
	}

	// sourcedAnswer shape: { "answer": "...", "sources": [...] }
	if answer, ok := parsed["answer"].(string); ok {
		printAnswer(query, answer)
		if sources, ok := parsed["sources"].([]any); ok && len(sources) > 0 {
			fmt.Println()
			printSources(sources)
		}
		return nil
	}

	// searchResults shape: { "results": [...] }
	if results, ok := parsed["results"].([]any); ok {
		if len(results) == 0 {
			fmt.Printf("No results for %q.\n", query)
			return nil
		}
		printResults(query, results)
		return nil
	}

	// Unknown shape (such as --output-type structured) - fall back to the
	// formatter, without the pages' terminal controls
	return render(stripTerminalControlsDeep(parsed))
}

func printAnswer(query, answer string) {
	header := colorizeText(fmt.Sprintf("Answer for %q:", query), termenv.ANSICyan)
	fmt.Println(header)
	fmt.Println()
	fmt.Println(displayText(answer))
}

func printSources(sources []any) {
	header := colorizeText("Sources:", termenv.ANSICyan)
	fmt.Println(header)
	for i, raw := range sources {
		src, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		title := stringField(src, "name", "title")
		url := stringField(src, "url")
		snippet := stringField(src, "snippet", "content")

		num := fmt.Sprintf("%d.", i+1)
		fmt.Printf("%s %s\n", colorizeText(num, termenv.ANSIYellow), displayText(title))
		if url != "" {
			fmt.Printf("   %s\n", colorizeText(apierrors.StripTerminalControls(url), termenv.ANSIBlue))
		}
		if snippet != "" {
			fmt.Printf("   %s\n", truncate(snippet, 240))
		}
	}
}

func printResults(query string, results []any) {
	header := colorizeText(fmt.Sprintf("Search results for %q (%d):", query, len(results)), termenv.ANSICyan)
	fmt.Println(header)
	fmt.Println()
	for i, raw := range results {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		title := stringField(item, "name", "title")
		url := stringField(item, "url")
		content := stringField(item, "content", "snippet", "description")

		num := fmt.Sprintf("%d.", i+1)
		fmt.Printf("%s %s\n", colorizeText(num, termenv.ANSIYellow), displayText(title))
		if url != "" {
			fmt.Printf("   %s\n", colorizeText(apierrors.StripTerminalControls(url), termenv.ANSIBlue))
		}
		if content != "" {
			fmt.Printf("   %s\n", truncate(content, 240))
		}
		if i < len(results)-1 {
			fmt.Println()
		}
	}
}

// displayText prepares text from a web page or search engine for the terminal.
// It decodes HTML entities (the API returns &#x27;, &amp;, etc.) so the text
// reads naturally, then strips the escape sequences and control characters a
// page could use to take over the terminal, including entity-encoded ones such
// as &#x1b;. JSON output stays raw.
func displayText(s string) string {
	return apierrors.StripTerminalControls(html.UnescapeString(s))
}

// stripTerminalControlsDeep strips terminal controls from every string value
// of a decoded JSON value. A map key holding one (or a backslash) is escaped
// instead, so two keys cannot collapse into one.
func stripTerminalControlsDeep(v any) any {
	switch x := v.(type) {
	case string:
		return apierrors.StripTerminalControls(x)
	case []any:
		for i := range x {
			x[i] = stripTerminalControlsDeep(x[i])
		}
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if strings.ContainsRune(k, '\\') || apierrors.StripTerminalControls(k) != k {
				q := strconv.Quote(k)
				k = q[1 : len(q)-1]
			}
			out[k] = stripTerminalControlsDeep(val)
		}
		return out
	}
	return v
}

// stringField returns the first non-empty string value among the given keys.
func stringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func truncate(s string, maxRunes int) string {
	s = displayText(s)
	s = strings.TrimSpace(s)
	// Collapse internal whitespace/newlines so multi-line snippets render on one line
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}

// colorizeText applies a color via the shared termenv output, respecting --no-color.
func colorizeText(s string, color termenv.ANSIColor) string {
	if noColor {
		return s
	}
	return termenvOutput.String(s).Foreground(color).String()
}
