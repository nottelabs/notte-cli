package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/nottelabs/notte-cli/internal/api"
	apierrors "github.com/nottelabs/notte-cli/internal/errors"
	"github.com/nottelabs/notte-cli/internal/output"
)

func init() { rootCmd.AddCommand(newPaymentCommand()) }

func newPaymentCommand() *cobra.Command {
	group := &cobra.Command{Use: "payment", Short: "Request a temporary card for a browser session"}
	var connectMode string
	connect := &cobra.Command{Use: "connect", Short: "Connect your Link wallet before requesting spending", Long: "Return a Link wallet connection URL and phrase. Open the URL to authorize Notte. Completion is detected in the background; this command does not wait. Run it again to retrieve the pending link or confirm connected. No browser session is required.", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if cmd.Flags().Changed("mode") && connectMode != "test" && connectMode != "live" {
			return errUsage("--mode must be test or live")
		}
		client, err := GetClient()
		if err != nil {
			return err
		}
		ctx, cancel := GetContextWithTimeout(cmd.Context())
		defer cancel()
		result, resp, raw, err := client.ConnectPaymentWallet(ctx, connectMode)
		if err != nil {
			return fmt.Errorf("wallet connection failed: %w", err)
		}
		if err := HandleAPIResponse(resp, raw); err != nil {
			return err
		}
		if result == nil || result.ID == "" || result.Status == "" {
			return fmt.Errorf("invalid wallet connection response")
		}
		if err := render(result); err != nil {
			return err
		}
		if result.Status == "failed" || result.Status == "expired" {
			return fmt.Errorf("wallet connection %s; run `%s` again", result.Status, paymentConnectCommand(connectMode)) //report:checked the status is one of the two above
		}
		return nil
	}}
	connect.Flags().StringVar(&connectMode, "mode", "", "Wallet mode: test or live (defaults to the API setting)")
	group.AddCommand(connect)
	var disconnectMode string
	disconnect := &cobra.Command{Use: "disconnect", Short: "Disconnect your Link wallet for one mode", Long: "Revoke and forget the selected wallet connection, then use payment connect to choose another account. The other mode is unaffected. Active payments and card cleanup must finish first.", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if cmd.Flags().Changed("mode") && disconnectMode != "test" && disconnectMode != "live" {
			return errUsage("--mode must be test or live")
		}
		client, err := GetClient()
		if err != nil {
			return err
		}
		ctx, cancel := GetContextWithTimeout(cmd.Context())
		defer cancel()
		result, resp, raw, err := client.DisconnectPaymentWallet(ctx, disconnectMode)
		if err != nil {
			return fmt.Errorf("wallet disconnect failed: %w", err)
		}
		if err := HandleAPIResponse(resp, raw); err != nil {
			return err
		}
		if result == nil || result.Status != "disconnected" || (result.Mode != "test" && result.Mode != "live") {
			return fmt.Errorf("invalid wallet disconnect response")
		}
		if text := textFormatter(); text != nil {
			_, _ = fmt.Fprintf(text.Writer, "Disconnected the %s Link wallet\n", result.Mode)
			printHint(text, paymentConnectCommand(result.Mode))
			return nil
		}
		return render(struct {
			Mode   string `json:"mode"`
			Status string `json:"status"`
		}{Mode: result.Mode, Status: result.Status})
	}}
	disconnect.Flags().StringVar(&disconnectMode, "mode", "", "Wallet mode: test or live (defaults to the API setting)")
	group.AddCommand(disconnect)

	var body api.SessionPaymentRequest
	var sessionID, key, amount string
	request := &cobra.Command{Use: "request", Short: "Request spending from a connected wallet and receive approval instructions", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if _, err := uuid.Parse(sessionID); err != nil {
			if err := ValidateSessionID(sessionID)(); err != nil {
				return err
			}
		}
		if len(amount) > 24 || !regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?$`).MatchString(amount) {
			return errUsage("--amount must be a positive decimal in currency units (e.g. 100.91)")
		}
		parsed, ok := new(big.Rat).SetString(amount)
		if !ok || parsed.Sign() <= 0 || parsed.Cmp(paymentAmountLimit(body.Currency)) > 0 {
			return errUsage("--amount must be positive and within the currency's spending limit")
		}
		// Preserve the user's decimal text; the API validates currency precision
		// and converts to Link minor units without floating-point arithmetic.
		body.Amount = amount
		if !regexp.MustCompile(`^[a-z]{3}$`).MatchString(body.Currency) {
			return errUsage("--currency must be three lowercase letters")
		}
		u, err := url.Parse(body.MerchantURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || utf8.RuneCountInString(body.MerchantURL) > 2048 {
			return errUsage("--merchant-url must be an HTTPS URL without credentials (maximum 2048 characters)")
		}
		if strings.TrimSpace(body.MerchantName) == "" || utf8.RuneCountInString(body.MerchantName) > 200 {
			return errUsage("--merchant-name must contain 1 to 200 characters")
		}
		if n := utf8.RuneCountInString(body.Description); n < 100 || n > 4000 {
			return errUsage("--description must contain 100 to 4000 characters")
		}
		if cmd.Flags().Changed("mode") && body.Mode != "test" && body.Mode != "live" {
			return errUsage("--mode must be test or live")
		}
		if key == "" {
			key, err = api.GenerateIdempotencyKey()
			if err != nil {
				return err
			}
		}
		if len(key) > 200 {
			return errUsage("--idempotency-key must be at most 200 characters")
		}
		// stderr keeps JSON stdout a single document and lets users replay an uncertain request.
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Idempotency key: %s\n", key)
		client, err := GetClient()
		if err != nil {
			return err
		}
		result, err := fetchPayment(cmd.Context(), client, sessionID, "", key, &body)
		if err != nil {
			return err
		}
		return render(result)
	}}
	f := request.Flags()
	f.StringVar(&sessionID, "session-id", "", "Existing browser session ID")
	f.StringVar(&amount, "amount", "", "Amount in currency units (100.91 = USD 100.91)")
	f.StringVar(&body.Currency, "currency", "usd", "Three-letter lowercase currency")
	f.StringVar(&body.MerchantURL, "merchant-url", "", "HTTPS merchant URL")
	f.StringVar(&body.MerchantName, "merchant-name", "", "Merchant name")
	f.StringVar(&body.Description, "description", "", "Purchase description (100 to 4000 characters)")
	f.StringVar(&body.Mode, "mode", "", "Payment mode: test or live (defaults to the API setting)")
	f.StringVar(&key, "idempotency-key", "", "Reuse this key with the same request to recover a previous attempt")
	for _, name := range []string{"session-id", "amount", "merchant-url", "merchant-name", "description"} {
		_ = request.MarkFlagRequired(name)
	}
	group.AddCommand(request)
	status := &cobra.Command{Use: "status PAYMENT_ID", Short: "Retrieve payment status and current approval instructions", Args: paymentIDArg, RunE: func(cmd *cobra.Command, args []string) error {
		client, err := GetClient()
		if err != nil {
			return err
		}
		result, err := fetchPayment(cmd.Context(), client, "", args[0], "", nil)
		if err != nil {
			return err
		}
		return render(result)
	}}
	var timeout time.Duration
	wait := &cobra.Command{Use: "wait PAYMENT_ID", Short: "Wait until credentials are ready or the payment fails", Long: "Wait until the temporary card is installed in the session vault. Ready does not mean a purchase succeeded. Connection, approval, and verification instructions appear on stderr. Exiting does not cancel provisioning.", Args: paymentIDArg, RunE: func(cmd *cobra.Command, args []string) error {
		if timeout < 0 {
			return errUsage("--wait-timeout must not be negative")
		}
		client, err := GetClient()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		return waitPayment(cmd, ctx, client, args[0], 2*time.Second)
	}}
	wait.Flags().DurationVar(&timeout, "wait-timeout", 0, "Maximum time to wait (e.g. 10m); zero waits until completion")
	group.AddCommand(status, wait)
	return group
}

func paymentIDArg(cmd *cobra.Command, args []string) error {
	if err := cobra.ExactArgs(1)(cmd, args); err != nil {
		return err
	}
	if _, err := uuid.Parse(args[0]); err != nil {
		return errUsage("payment ID must be a UUID")
	}
	return nil
}

func fetchPayment(ctx context.Context, client *api.NotteClient, sessionID, paymentID, key string, body *api.SessionPaymentRequest) (*api.PaymentStatus, error) {
	ctx, cancel := GetContextWithTimeout(ctx)
	defer cancel()
	result, resp, raw, err := client.Payment(ctx, sessionID, paymentID, key, body)
	if err != nil {
		return nil, fmt.Errorf("payment request failed: %w", err)
	}
	if resp != nil && resp.StatusCode == 409 {
		var detail struct {
			Detail string `json:"detail"`
		}
		if json.Unmarshal(raw, &detail) == nil && detail.Detail == "wallet_not_connected" {
			if body == nil {
				return nil, fmt.Errorf("wallet_not_connected: reconnect with `notte payment connect --mode test` or `--mode live`, matching the original payment mode, then retry")
			}
			return nil, fmt.Errorf("wallet_not_connected: run `%s`, complete authorization, then retry this request", paymentConnectCommand(body.Mode)) //report:checked the CLI's own request
		}
	}
	if err := HandleAPIResponse(resp, raw); err != nil {
		return nil, err
	}
	if result == nil || result.ID == "" || result.Status == "" {
		return nil, fmt.Errorf("invalid payment response: missing ID or status")
	}
	return result, nil
}

func waitPayment(cmd *cobra.Command, ctx context.Context, client *api.NotteClient, id string, interval time.Duration) error {
	lastInstructions := ""
	for {
		result, err := fetchPayment(ctx, client, "", id, "", nil)
		if err != nil {
			return fmt.Errorf("stopped waiting for payment %s: %w; provisioning continues; resume with `notte payment wait %s`", id, err, id)
		}
		instructions := ""
		if result.Status == "awaiting_connection" && result.ConnectionURL != nil {
			instructions = "Connect wallet: " + *result.ConnectionURL
			if result.ConnectionPhrase != nil {
				instructions += "\nPhrase: " + *result.ConnectionPhrase
			}
		}
		if result.Status == "awaiting_approval" && result.ApprovalURL != nil {
			instructions = "Approve spending: " + *result.ApprovalURL
		}
		if result.NextAction != nil {
			instructions = "Wallet verification required: " + result.NextAction.Type
			if result.NextAction.ActionURL != nil {
				instructions += "\nComplete verification: " + *result.NextAction.ActionURL
			}
			if result.NextAction.Resolution == "auto_resume" {
				instructions += "\nWaiting for Link to verify completion; this request will resume automatically."
			} else {
				instructions += "\nAfter completing this action, run `notte payment request` again with a new idempotency key."
			}
		}
		if instructions != "" && instructions != lastInstructions {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), output.StripControls(instructions))
			lastInstructions = instructions
		}
		switch result.Status {
		case "ready":
			return render(result)
		case "declined", "expired", "failed", "closed":
			// The status is one of the four above; the error code is the API's.
			kind := "payment ended with status " + result.Status
			if code := apierrors.ReportCode(paymentErrorCode(result)); code != "" {
				kind += " (error_code: " + code + ")"
			}
			return apierrors.Remote(kind, fmt.Sprintf("payment %s ended with status %s (error_code: %s)", id, result.Status, paymentErrorCode(result)))
		case "requires_action":
			if result.NextAction == nil || result.NextAction.Resolution != "auto_resume" {
				return fmt.Errorf("payment %s requires a new request after wallet verification; inspect with `notte payment status %s`", id, id)
			}
		case "creating", "awaiting_connection", "awaiting_approval", "approved", "provisioning":
		default:
			return apierrors.Remote("unknown payment status", fmt.Sprintf("unknown payment status %q; inspect with `notte payment status %s`", result.Status, id))
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("stopped waiting for payment %s: %w; provisioning continues; resume with `notte payment wait %s`", id, ctx.Err(), id)
		case <-timer.C:
		}
	}
}

func paymentErrorCode(p *api.PaymentStatus) string {
	if p.ErrorCode != nil {
		return *p.ErrorCode
	}
	return "none"
}

// Stripe represents these currencies in whole units. Other supported currencies,
// including ISK and UGX, use hundredths on the wire. The API remains authoritative
// for currency availability and precision.
func paymentAmountLimit(currency string) *big.Rat {
	switch currency {
	case "bif", "clp", "djf", "gnf", "jpy", "kmf", "krw", "mga", "pyg", "rwf", "vnd", "vuv", "xaf", "xof", "xpf":
		return big.NewRat(50000, 1)
	default:
		return big.NewRat(500, 1)
	}
}

func paymentConnectCommand(mode string) string {
	command := "notte payment connect"
	if mode != "" {
		command += " --mode " + mode
	}
	return command
}
