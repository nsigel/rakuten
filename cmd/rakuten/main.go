package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nsigel/rakuten"
)

var version = "dev"

type app struct {
	client     *rakuten.Client
	httpClient *http.Client
	configDir  string
	timeout    time.Duration
	output     string
	in         io.Reader
	out        io.Writer
	errOut     io.Writer
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, nil))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, httpClient *http.Client) int {
	a := &app{httpClient: httpClient, in: stdin, out: stdout, errOut: stderr}
	root := a.newRootCmd()
	root.SetArgs(args)
	if err := root.ExecuteContext(ctx); err != nil {
		return writeError(stderr, err, a.output == "text")
	}
	return 0
}

func defaultConfigDir() string {
	if env := strings.TrimSpace(os.Getenv("RAKUTEN_CONFIG_DIR")); env != "" {
		return env
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "rakuten")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "rakuten")
	}
	return ".rakuten"
}

func (a *app) newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "rakuten",
		Short:         "Rakuten Ichiba from the command line",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if a.output != "json" && a.output != "text" {
				return fmt.Errorf("output must be json or text")
			}
			if a.timeout < 0 {
				return fmt.Errorf("timeout must not be negative")
			}
			if cmd.Name() == "help" || cmd.Name() == "completion" {
				return nil
			}
			dir := strings.TrimSpace(a.configDir)
			if dir == "" {
				dir = defaultConfigDir()
			}
			absDir, err := filepath.Abs(dir)
			if err != nil {
				return err
			}
			a.configDir = absDir
			a.client, err = rakuten.New(rakuten.Options{
				HTTPClient:   a.httpClient,
				SessionStore: rakuten.NewFileStore(filepath.Join(absDir, "session.json")),
			})
			return err
		},
	}
	root.SetIn(a.in)
	root.SetOut(a.out)
	root.SetErr(a.errOut)

	pf := root.PersistentFlags()
	pf.StringVar(&a.configDir, "config", "", "config directory")
	pf.DurationVar(&a.timeout, "timeout", 30*time.Second, "request timeout")
	pf.StringVarP(&a.output, "output", "o", "json", "output format (json|text)")

	root.AddCommand(
		a.newLoginCmd(),
		a.newLogoutCmd(),
		a.newWhoAmICmd(),
		a.newSearchCmd(),
		a.newItemCmd(),
		a.newOffersCmd(),
		a.newReviewsCmd(),
		a.newCartCmd(),
		a.newCheckoutCmd(),
		a.newOrderCmd(),
	)
	return root
}

func (a *app) timeoutCtx(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	if a.timeout == 0 {
		return context.WithCancel(cmd.Context())
	}
	return context.WithTimeout(cmd.Context(), a.timeout)
}

func (a *app) writeJSON(v any) error {
	enc := json.NewEncoder(a.out)
	enc.SetEscapeHTML(false)
	if f, ok := a.out.(*os.File); ok {
		if info, err := f.Stat(); err == nil && (info.Mode()&os.ModeCharDevice) != 0 {
			enc.SetIndent("", "  ")
		}
	}
	return enc.Encode(v)
}

func (a *app) checkoutPath(id string) string {
	safe := strings.TrimLeft(strings.NewReplacer("/", "_", "\\", "_").Replace(id), ".")
	if safe == "" {
		safe = "_"
	}
	return filepath.Join(a.configDir, "checkouts", safe+".json")
}

func writePrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

var errorMappings = []struct {
	target error
	code   string
	exit   int
}{
	{rakuten.ErrLoginRequired, "login_required", 10},
	{rakuten.ErrBadCredentials, "bad_credentials", 12},
	{rakuten.ErrNotFound, "not_found", 30},
	{rakuten.ErrOutOfStock, "out_of_stock", 31},
	{rakuten.ErrCartEmpty, "cart_empty", 40},
	{rakuten.ErrCartChanged, "cart_changed", 41},
	{rakuten.ErrQuantityLimit, "quantity_limit", 42},
	{rakuten.ErrRateLimited, "rate_limited", 50},
	{rakuten.ErrInvalidInput, "invalid_input", 2},
}

func writeError(w io.Writer, err error, text bool) int {
	code, exit := "error", 1
	for _, m := range errorMappings {
		if errors.Is(err, m.target) {
			code, exit = m.code, m.exit
			break
		}
	}
	var stepUp *rakuten.StepUpError
	hasStepUp := errors.As(err, &stepUp) && stepUp.URL != ""
	var verif *rakuten.VerificationRequiredError
	hasVerif := errors.As(err, &verif) && verif.Kind != ""

	if text {
		fmt.Fprintf(w, "Error: %s\n", err.Error())
		if hasStepUp {
			fmt.Fprintf(w, "Verification URL: %s\n", stepUp.URL)
		}
		return exit
	}
	payload := map[string]any{"code": code, "message": err.Error()}
	if hasStepUp {
		payload["verificationUrl"] = stepUp.URL
	}
	if hasVerif {
		payload["verificationKind"] = verif.Kind
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
	return exit
}
