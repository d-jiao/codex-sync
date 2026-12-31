package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/AlecAivazis/survey/v2"
	"github.com/spf13/cobra"

	"github.com/d-jiao/codex-sync/internal/config"
	"github.com/d-jiao/codex-sync/internal/crypto"
	"github.com/d-jiao/codex-sync/internal/desktop"
	"github.com/d-jiao/codex-sync/internal/paths"
	"github.com/d-jiao/codex-sync/internal/storage"
	"github.com/d-jiao/codex-sync/internal/sync"
	"github.com/d-jiao/codex-sync/internal/util"

	// Register storage adapters
	_ "github.com/d-jiao/codex-sync/internal/storage/gcs"
	_ "github.com/d-jiao/codex-sync/internal/storage/r2"
	_ "github.com/d-jiao/codex-sync/internal/storage/s3"
	_ "github.com/d-jiao/codex-sync/internal/storage/webdav"
)

var (
	version = "dev" // Set via ldflags at build time: -ldflags "-X main.version=x.x.x"
	quiet   bool
)

// ANSI color codes
const (
	colorReset  = "\033[0m"
	colorBold   = "\033[1m"
	colorDim    = "\033[2m"
	colorCyan   = "\033[36m"
	colorGreen  = "\033[32m"
	colorYellow = "\033[33m"
)

func main() {
	enableANSI()
	rootCmd := &cobra.Command{
		Use:     "codex-sync",
		Short:   "Sync Codex sessions across devices",
		Long:    `A CLI tool to sync your Codex home (~/.codex, or $CODEX_HOME) across devices using cloud storage with encryption.`,
		Version: version,
	}

	rootCmd.PersistentFlags().BoolVarP(&quiet, "quiet", "q", false, "Suppress output")

	rootCmd.AddCommand(
		initCmd(),
		pushCmd(),
		pullCmd(),
		statusCmd(),
		diffCmd(),
		conflictsCmd(),
		trashCmd(),
		resetCmd(),
		updateCmd(),
		changelogCmd(),
		pathsCmd(),
		desktopCmd(),
	)

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func printBanner() {
	fmt.Println()
	fmt.Printf("  %sWelcome to Codex Sync!%s %sv%s%s\n", colorBold, colorReset, colorDim, version, colorReset)
	fmt.Println()

	// Block-style ASCII art - CODEX SYNC on one line
	fmt.Printf("%s", colorCyan)
	fmt.Println("  ██████╗ ██████╗ ██████╗ ███████╗██╗  ██╗  ███████╗██╗   ██╗███╗   ██╗ ██████╗")
	fmt.Println("  ██╔════╝██╔═══██╗██╔══██╗██╔════╝╚██╗██╔╝  ██╔════╝╚██╗ ██╔╝████╗  ██║██╔════╝")
	fmt.Println("  ██║     ██║   ██║██║  ██║█████╗   ╚███╔╝   ███████╗ ╚████╔╝ ██╔██╗ ██║██║     ")
	fmt.Println("  ██║     ██║   ██║██║  ██║██╔══╝   ██╔██╗   ╚════██║  ╚██╔╝  ██║╚██╗██║██║     ")
	fmt.Println("  ╚██████╗╚██████╔╝██████╔╝███████╗██╔╝ ██╗  ███████║   ██║   ██║ ╚████║╚██████╗")
	fmt.Println("   ╚═════╝ ╚═════╝ ╚═════╝ ╚══════╝╚═╝  ╚═╝  ╚══════╝   ╚═╝   ╚═╝  ╚═══╝ ╚═════╝")
	fmt.Printf("%s\n", colorReset)

	fmt.Printf("  %sSync your Codex sessions across all your devices.%s\n", colorDim, colorReset)
	fmt.Printf("  %sIssues & PRs welcome: %shttps://github.com/d-jiao/codex-sync%s\n", colorDim, colorCyan, colorReset)
	fmt.Println()
}

func printStep(step int, total int, text string) {
	fmt.Printf("\n%s[%d/%d]%s %s%s%s\n", colorCyan, step, total, colorReset, colorBold, text, colorReset)
}

func printInfo(text string) {
	fmt.Printf("      %s%s%s\n", colorDim, text, colorReset)
}

func printSuccess(text string) {
	fmt.Printf("  %s%s%s\n", colorGreen, text, colorReset)
}

func printWarning(text string) {
	fmt.Printf("  %s%s%s\n", colorYellow, text, colorReset)
}

// reportSyncErrors prints per-file push/pull errors to w — stderr in practice,
// even with -q, so the launchd log shows why the daily job stopped — and
// returns a non-nil error when there were any, so `pull -q && push -q` halts
// with a failing exit code. The list is printed exactly once; the pretty
// summary only counts failures. A failed sync is not a usage mistake, so the
// usage text is silenced for this error.
func reportSyncErrors(cmd *cobra.Command, w io.Writer, errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	if quiet {
		for _, e := range errs {
			_, _ = fmt.Fprintf(w, "codex-sync: %v\n", e)
		}
	} else {
		_, _ = fmt.Fprintf(w, "\n%sErrors:%s\n", colorYellow, colorReset)
		for _, e := range errs {
			_, _ = fmt.Fprintf(w, "  %s•%s %v\n", colorYellow, colorReset, e)
		}
	}
	cmd.SilenceUsage = true
	return fmt.Errorf("%d file(s) failed; see above", len(errs))
}

func initCmd() *cobra.Command {
	var provider, bucket string
	var scope string
	var usePassphrase, force bool

	// R2 flags
	var accountID, accessKey, secretKey string

	// S3 flags
	var s3Region string

	// S3-compatible (custom endpoint) flags
	var s3Endpoint string
	var s3UsePathStyle bool

	// GCS flags
	var gcsProjectID, gcsCredentialsFile string

	// WebDAV flags
	var webdavURL, webdavUsername, webdavPassword, webdavPathPrefix string

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize codex-sync configuration",
		Long: `Set up cloud storage credentials and generate encryption keys.

Supported providers:
  - r2:            Cloudflare R2 (S3-compatible, free tier: 10GB)
  - s3:            Amazon S3
  - gcs:           Google Cloud Storage
  - s3-compatible: Any S3-compatible provider via custom endpoint (Backblaze B2, MinIO, Wasabi, ...)
  - webdav:        WebDAV (Nextcloud, ownCloud, etc. - self-hosted)

Examples:
  codex-sync init                # Full setup wizard
  codex-sync init --passphrase   # Re-enter passphrase only (keeps storage config)
  codex-sync init --force        # Reset everything, start fresh
  codex-sync init --provider s3-compatible --endpoint https://s3.us-west-004.backblazeb2.com   # Backblaze B2`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Show banner
			printBanner()

			ctx := context.Background()
			keyPath := config.AgeKeyFilePath()

			// Special case: --passphrase with existing config = just regenerate key
			if usePassphrase && config.Exists() && !force {
				return initPassphraseOnly(ctx, keyPath)
			}

			// Normal flow: full setup
			return initFullSetup(ctx, keyPath, provider, bucket, accountID, accessKey, secretKey, s3Region, s3Endpoint, s3UsePathStyle, gcsProjectID, gcsCredentialsFile, webdavURL, webdavUsername, webdavPassword, webdavPathPrefix, scope, usePassphrase, force)
		},
	}

	// Provider selection
	cmd.Flags().StringVar(&provider, "provider", "", "Storage provider: r2, s3, gcs, s3-compatible, or webdav")
	cmd.Flags().StringVar(&scope, "scope", "", "Sync scope: 'full' (default: sessions + config, rules, skills, memories) or 'sessions' (conversation data only)")
	cmd.Flags().StringVar(&bucket, "bucket", "", "Bucket name")
	cmd.Flags().BoolVar(&usePassphrase, "passphrase", false, "Derive encryption key from passphrase")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Overwrite existing config/key without prompting")

	// R2 flags
	cmd.Flags().StringVar(&accountID, "account-id", "", "Cloudflare Account ID (R2)")
	cmd.Flags().StringVar(&accessKey, "access-key", "", "Access Key ID (R2/S3)")
	cmd.Flags().StringVar(&secretKey, "secret-key", "", "Secret Access Key (R2/S3)")

	// S3 flags
	cmd.Flags().StringVar(&s3Region, "region", "", "Region (S3 / S3-compatible)")

	// S3-compatible flags
	cmd.Flags().StringVar(&s3Endpoint, "endpoint", "", "Custom S3-compatible endpoint URL (e.g. https://s3.us-west-004.backblazeb2.com)")
	cmd.Flags().BoolVar(&s3UsePathStyle, "use-path-style", false, "Use path-style URLs (endpoint/bucket/key) for S3-compatible endpoints that don't resolve buckets as subdomains (e.g. Ceph, MinIO)")

	// GCS flags
	cmd.Flags().StringVar(&gcsProjectID, "project-id", "", "GCP Project ID (GCS)")
	cmd.Flags().StringVar(&gcsCredentialsFile, "credentials-file", "", "Path to GCS credentials JSON file")

	// WebDAV flags
	cmd.Flags().StringVar(&webdavURL, "webdav-url", "", "WebDAV URL (e.g. https://cloud.example.com/remote.php/dav/files/user/)")
	cmd.Flags().StringVar(&webdavUsername, "webdav-username", "", "WebDAV username")
	cmd.Flags().StringVar(&webdavPassword, "webdav-password", "", "WebDAV app password")
	cmd.Flags().StringVar(&webdavPathPrefix, "webdav-path-prefix", "codex-sync", "WebDAV path prefix (subdirectory)")

	return cmd
}

// initPassphraseOnly handles the case where user just wants to re-enter passphrase
// keeping existing storage configuration
func initPassphraseOnly(ctx context.Context, keyPath string) error {
	existingCfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load existing config: %w", err)
	}

	storageCfg := existingCfg.GetStorageConfig()
	store, err := storage.New(storageCfg)
	if err != nil {
		return fmt.Errorf("failed to connect to storage: %w", err)
	}

	fmt.Printf("  %sUsing existing storage config:%s %s/%s\n\n",
		colorDim, colorReset, storageCfg.Provider, storageCfg.Bucket)

	printInfo("Use the SAME passphrase on all devices.")

	shouldClearRemote, err := enterPassphraseAndVerify(ctx, store, keyPath)
	if err != nil {
		return err
	}

	// Clear remote if user chose to start fresh
	if shouldClearRemote {
		fmt.Printf("%s⋯%s Clearing remote files...\n", colorDim, colorReset)
		if err := clearRemoteStorage(ctx, store); err != nil {
			printWarning("Failed to clear remote: " + err.Error())
		} else {
			printSuccess("Remote files cleared")
		}
	}

	fmt.Println()
	fmt.Println(colorGreen + "  Passphrase updated!" + colorReset)
	fmt.Println()

	return nil
}

// resolveScope validates a --scope value, prompting interactively when empty.
// Returns "full" or "sessions". "sessions" syncs only portable conversation
// data; "full" syncs everything (the historical default).
func resolveScope(scope string) (string, error) {
	switch scope {
	case config.ScopeFull, config.ScopeSessions:
		return scope, nil
	case "":
		prompt := &survey.Select{
			Message: "What should be synced?",
			Options: []string{
				"Everything — sessions, names, history, attachments, config.toml, rules, skills, memories (recommended)",
				"Sessions only — conversations, names, history and attachments",
			},
		}
		var c int
		if err := survey.AskOne(prompt, &c); err != nil {
			return "", err
		}
		if c == 1 {
			return config.ScopeSessions, nil
		}
		return config.ScopeFull, nil
	default:
		return "", fmt.Errorf("invalid --scope %q (use \"full\" or \"sessions\")", scope)
	}
}

// initFullSetup handles the full init wizard
func initFullSetup(ctx context.Context, keyPath, provider, bucket, accountID, accessKey, secretKey, s3Region, s3Endpoint string, s3UsePathStyle bool, gcsProjectID, gcsCredentialsFile, webdavURL, webdavUsername, webdavPassword, webdavPathPrefix, scope string, usePassphrase, force bool) error {
	if config.Exists() && !force {
		var overwrite bool
		prompt := &survey.Confirm{
			Message: "Configuration already exists. Overwrite?",
			Default: false,
		}
		if err := survey.AskOne(prompt, &overwrite); err != nil || !overwrite {
			fmt.Println("  Aborted.")
			return nil
		}
		fmt.Println()
	}

	// Step 1: Select provider
	printStep(1, 3, "Select Storage Provider")
	fmt.Println()

	if provider == "" {
		prompt := &survey.Select{
			Message: "Choose your cloud storage provider:",
			Options: []string{
				"Cloudflare R2 (recommended - free tier: 10GB)",
				"Amazon S3",
				"Google Cloud Storage",
				"S3-compatible (custom endpoint) — Backblaze B2, MinIO, Wasabi, ...",
				"WebDAV (Nextcloud, ownCloud, etc. - self-hosted)",
			},
		}
		var choice int
		if err := survey.AskOne(prompt, &choice); err != nil {
			return err
		}
		switch choice {
		case 0:
			provider = "r2"
		case 1:
			provider = "s3"
		case 2:
			provider = "gcs"
		case 3:
			provider = "s3-compatible"
		case 4:
			provider = "webdav"
		}
	}

	var storageCfg *storage.StorageConfig
	var err error
	fmt.Println()

	switch provider {
	case "r2":
		storageCfg, err = runR2Wizard(accountID, accessKey, secretKey, bucket)
	case "s3":
		storageCfg, err = runS3Wizard(accessKey, secretKey, s3Region, bucket)
	case "gcs":
		storageCfg, err = runGCSWizard(gcsProjectID, gcsCredentialsFile, bucket)
	case "s3-compatible":
		storageCfg, err = runS3CompatibleWizard(s3Endpoint, accessKey, secretKey, s3Region, bucket, s3UsePathStyle)
	case "webdav":
		storageCfg, err = runWebDAVWizard(webdavURL, webdavUsername, webdavPassword, webdavPathPrefix)
	default:
		return fmt.Errorf("unsupported provider: %s", provider)
	}

	if err != nil {
		return err
	}
	if storageCfg == nil {
		return fmt.Errorf("setup cancelled")
	}

	// Step 2: Encryption setup
	fmt.Println()
	printStep(2, 3, "Set Up Encryption")
	printInfo("Files are encrypted with 'age' before upload.")
	fmt.Println()

	configDir := config.ConfigDirPath()
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	// Check if we should use passphrase mode
	if !usePassphrase && !crypto.KeyExists(keyPath) {
		prompt := &survey.Select{
			Message: "Choose encryption key method:",
			Options: []string{
				"Passphrase (recommended) - same key on all devices",
				"Random key - must copy key file to other devices",
			},
		}
		var choice int
		if err := survey.AskOne(prompt, &choice); err != nil {
			return err
		}
		usePassphrase = choice == 0
		fmt.Println()
	}

	// Create storage client early so we can verify key matches remote
	store, err := storage.New(storageCfg)
	if err != nil {
		if strings.Contains(err.Error(), "could not find default credentials") {
			printWarning("GCS Application Default Credentials not configured.")
			fmt.Println()
			printInfo("To set up ADC, run:")
			fmt.Printf("  %sgcloud auth application-default login%s\n", colorCyan, colorReset)
			fmt.Println()
			printInfo("Or use a service account JSON file instead.")
			return fmt.Errorf("GCS credentials not configured")
		}
		return fmt.Errorf("failed to create storage client: %w", err)
	}

	shouldClearRemote := false

	if usePassphrase {
		if crypto.KeyExists(keyPath) && !force {
			var overwriteKey bool
			prompt := &survey.Confirm{
				Message: "Encryption key already exists. Overwrite?",
				Default: false,
			}
			if err := survey.AskOne(prompt, &overwriteKey); err != nil || !overwriteKey {
				printSuccess("Using existing key")
				goto skipKeyGen
			}
		}

		printInfo("Use the SAME passphrase on all devices.")
		shouldClearRemote, err = enterPassphraseAndVerify(ctx, store, keyPath)
		if err != nil {
			return err
		}

	} else if !crypto.KeyExists(keyPath) {
		if err := crypto.GenerateKey(keyPath); err != nil {
			return fmt.Errorf("failed to generate key: %w", err)
		}
		printSuccess("Key generated: " + keyPath)
		printWarning("Back up this file! You need it on other devices.")
	} else {
		printSuccess("Using existing key")
	}
skipKeyGen:

	// Step 3: Test Connection
	fmt.Println()
	printStep(3, 3, "Test Connection")

	exists, err := store.BucketExists(ctx)
	if err != nil {
		return fmt.Errorf("could not verify bucket '%s': %w", storageCfg.Bucket, err)
	} else if !exists {
		if storageCfg.Provider == storage.ProviderWebDAV {
			return fmt.Errorf("could not access WebDAV path '%s' - check your URL and credentials", storageCfg.PathPrefix)
		}
		return fmt.Errorf("bucket '%s' does not exist. Please create it first in your storage provider's console.\n  For R2: https://dash.cloudflare.com/ → R2 → Create bucket\n  For S3: https://console.aws.amazon.com/s3/ → Create bucket (use 'automatic' location)\n  For GCS: https://console.cloud.google.com/storage/ → Create bucket", storageCfg.Bucket)
	}
	if storageCfg.Provider == storage.ProviderWebDAV {
		printSuccess("Connected to WebDAV ('" + storageCfg.PathPrefix + "')")
	} else {
		printSuccess("Connected to '" + storageCfg.Bucket + "'")
	}

	// Clear remote if user chose to start fresh
	if shouldClearRemote {
		fmt.Printf("%s⋯%s Clearing remote files...\n", colorDim, colorReset)
		if err := clearRemoteStorage(ctx, store); err != nil {
			printWarning("Failed to clear remote: " + err.Error())
		} else {
			printSuccess("Remote files cleared")
		}
	}

	// Verify encryption key can decrypt remote files (if any exist)
	if !shouldClearRemote {
		if err := verifyKeyMatchesRemote(ctx, store, keyPath); err != nil {
			fmt.Println()
			printWarning("Encryption key cannot decrypt remote files!")
			printInfo("The remote bucket has files encrypted with a different key.")
			fmt.Println()
			printInfo("Options:")
			printInfo("  1. Run 'codex-sync init --passphrase' to try a different passphrase")
			printInfo("  2. Copy the age-key.txt from your original device")
			printInfo("  3. Run 'codex-sync reset --remote' to clear remote and start fresh")
			fmt.Println()
			return fmt.Errorf("encryption key mismatch - cannot sync with remote")
		}
		printSuccess("Encryption key verified")
	}

	// Resolve sync scope (prompts if not provided via --scope)
	scope, err = resolveScope(scope)
	if err != nil {
		return err
	}

	// Save config
	cfg := &config.Config{
		Storage:       storageCfg,
		EncryptionKey: "~/.codex-sync/age-key.txt",
	}
	if scope == config.ScopeSessions {
		cfg.Scope = config.ScopeSessions
	}

	if err := config.Save(cfg); err != nil {
		return err
	}

	// Done
	fmt.Println()
	printInfo("Codex home: " + config.BaseDir())
	fmt.Println()
	fmt.Println(colorGreen + "  Setup complete!" + colorReset)
	fmt.Println()
	printInfo("Run 'codex-sync push' to upload your sessions")
	printInfo("Run 'codex-sync pull' on other devices to sync")
	fmt.Println()

	return nil
}

// enterPassphraseAndVerify prompts for passphrase and verifies against remote
// Returns shouldClearRemote flag
func enterPassphraseAndVerify(ctx context.Context, store storage.Storage, keyPath string) (bool, error) {
	for {
		var passphrase string
		for {
			prompt := &survey.Password{
				Message: "Passphrase (min 12 chars):",
			}
			if err := survey.AskOne(prompt, &passphrase); err != nil {
				return false, err
			}

			if err := crypto.ValidatePassphraseStrength(passphrase); err != nil {
				printWarning(err.Error())
				continue
			}

			var confirm string
			confirmPrompt := &survey.Password{
				Message: "Confirm passphrase:",
			}
			if err := survey.AskOne(confirmPrompt, &confirm); err != nil {
				return false, err
			}

			if passphrase != confirm {
				printWarning("Passphrases don't match.")
				continue
			}
			break
		}

		if err := crypto.GenerateKeyFromPassphrase(keyPath, passphrase); err != nil {
			return false, fmt.Errorf("failed to generate key: %w", err)
		}

		// Verify the key matches existing remote files (if any)
		if err := verifyKeyMatchesRemote(ctx, store, keyPath); err != nil {
			// Key mismatch detected - ask user what to do
			action, actionErr := handleKeyMismatch()
			if actionErr != nil {
				return false, actionErr
			}

			switch action {
			case actionRetryPassphrase:
				_ = os.Remove(keyPath)
				fmt.Println()
				printInfo("Enter a different passphrase:")
				continue
			case actionClearRemote:
				printSuccess("Key derived from passphrase")
				printInfo("Remote files will be cleared...")
				return true, nil
			case actionAbort:
				_ = os.Remove(keyPath)
				return false, fmt.Errorf("setup aborted")
			}
		}

		printSuccess("Key derived from passphrase")
		return false, nil
	}
}

func runR2Wizard(accountID, accessKey, secretKey, bucket string) (*storage.StorageConfig, error) {
	fmt.Printf("  %sCloudflare R2 Setup%s\n\n", colorBold, colorReset)
	printInfo("You need a Cloudflare R2 bucket and API token.")
	printInfo("R2 free tier includes 10GB storage.")
	fmt.Println()
	fmt.Printf("  %s1.%s Create bucket: %shttps://dash.cloudflare.com/?to=/:account/r2/new%s\n",
		colorCyan, colorReset, colorDim, colorReset)
	fmt.Printf("  %s2.%s Create API token: %shttps://dash.cloudflare.com/?to=/:account/r2/api-tokens%s\n",
		colorCyan, colorReset, colorDim, colorReset)
	printInfo("   Select 'Object Read & Write' permission")
	fmt.Println()

	answers := struct {
		AccountID string
		AccessKey string
		SecretKey string
		Bucket    string
	}{
		AccountID: accountID,
		AccessKey: accessKey,
		SecretKey: secretKey,
		Bucket:    bucket,
	}

	questions := []*survey.Question{
		{
			Name: "AccountID",
			Prompt: &survey.Input{
				Message: "Account ID:",
				Help:    "Found in URL: dash.cloudflare.com/<ACCOUNT_ID>/r2",
				Default: accountID,
			},
			Validate: survey.Required,
		},
		{
			Name: "AccessKey",
			Prompt: &survey.Input{
				Message: "Access Key ID:",
				Default: accessKey,
			},
			Validate: survey.Required,
		},
		{
			Name: "SecretKey",
			Prompt: &survey.Password{
				Message: "Secret Access Key:",
			},
			Validate: survey.Required,
		},
		{
			Name: "Bucket",
			Prompt: &survey.Input{
				Message: "Bucket name:",
				Default: "codex-sync",
			},
			Validate: survey.Required,
		},
	}

	if err := survey.Ask(questions, &answers); err != nil {
		return nil, err
	}

	return &storage.StorageConfig{
		Provider:        storage.ProviderR2,
		Bucket:          answers.Bucket,
		AccountID:       answers.AccountID,
		AccessKeyID:     answers.AccessKey,
		SecretAccessKey: answers.SecretKey,
	}, nil
}

func runS3Wizard(accessKey, secretKey, region, bucket string) (*storage.StorageConfig, error) {
	fmt.Printf("  %sAmazon S3 Setup%s\n\n", colorBold, colorReset)
	printInfo("You need an AWS S3 bucket and IAM credentials.")
	fmt.Println()
	fmt.Printf("  %s1.%s Create bucket: %shttps://s3.console.aws.amazon.com/s3/bucket/create%s\n",
		colorCyan, colorReset, colorDim, colorReset)
	fmt.Printf("  %s2.%s Create access keys: %shttps://console.aws.amazon.com/iam/home#/security_credentials%s\n",
		colorCyan, colorReset, colorDim, colorReset)
	fmt.Println()

	answers := struct {
		AccessKey string
		SecretKey string
		Region    string
		Bucket    string
	}{
		AccessKey: accessKey,
		SecretKey: secretKey,
		Region:    region,
		Bucket:    bucket,
	}

	questions := []*survey.Question{
		{
			Name: "AccessKey",
			Prompt: &survey.Input{
				Message: "Access Key ID:",
				Default: accessKey,
			},
			Validate: survey.Required,
		},
		{
			Name: "SecretKey",
			Prompt: &survey.Password{
				Message: "Secret Access Key:",
			},
			Validate: survey.Required,
		},
		{
			Name: "Region",
			Prompt: &survey.Select{
				Message: "AWS Region:",
				Options: []string{
					"us-east-1",
					"us-east-2",
					"us-west-1",
					"us-west-2",
					"eu-west-1",
					"eu-west-2",
					"eu-central-1",
					"ap-northeast-1",
					"ap-southeast-1",
					"ap-southeast-2",
				},
				Default: "us-east-1",
				Description: func(value string, index int) string {
					descriptions := map[string]string{
						"us-east-1":      "US East (N. Virginia)",
						"us-east-2":      "US East (Ohio)",
						"us-west-1":      "US West (N. California)",
						"us-west-2":      "US West (Oregon)",
						"eu-west-1":      "Europe (Ireland)",
						"eu-west-2":      "Europe (London)",
						"eu-central-1":   "Europe (Frankfurt)",
						"ap-northeast-1": "Asia Pacific (Tokyo)",
						"ap-southeast-1": "Asia Pacific (Singapore)",
						"ap-southeast-2": "Asia Pacific (Sydney)",
					}
					return descriptions[value]
				},
			},
		},
		{
			Name: "Bucket",
			Prompt: &survey.Input{
				Message: "Bucket name:",
				Default: "codex-sync",
			},
			Validate: survey.Required,
		},
	}

	if err := survey.Ask(questions, &answers); err != nil {
		return nil, err
	}

	return &storage.StorageConfig{
		Provider:        storage.ProviderS3,
		Bucket:          answers.Bucket,
		AccessKeyID:     answers.AccessKey,
		SecretAccessKey: answers.SecretKey,
		Region:          answers.Region,
	}, nil
}

// runS3CompatibleWizard configures any S3-compatible provider (Backblaze B2,
// MinIO, Wasabi, DigitalOcean Spaces, ...) by collecting a custom endpoint URL.
// It reuses the S3 storage engine (ProviderS3 with Endpoint set); the engine
// relaxes checksum behavior for custom endpoints so these providers accept the
// uploads. The signing region is pre-filled from the endpoint when derivable.
func runS3CompatibleWizard(endpoint, accessKey, secretKey, region, bucket string, usePathStyle bool) (*storage.StorageConfig, error) {
	fmt.Printf("  %sS3-Compatible Setup%s\n\n", colorBold, colorReset)
	printInfo("Works with any S3-compatible provider: Backblaze B2, MinIO, Wasabi, DigitalOcean Spaces, ...")
	fmt.Println()
	printInfo("You need the provider's S3 endpoint URL, an access key/secret, and a bucket.")
	fmt.Println()

	// Ask the endpoint first so the signing region can be derived from it.
	if endpoint == "" {
		q := &survey.Input{
			Message: "S3 endpoint URL:",
			Help:    "e.g. https://s3.us-west-004.backblazeb2.com (Backblaze B2)",
		}
		if err := survey.AskOne(q, &endpoint, survey.WithValidator(survey.Required)); err != nil {
			return nil, err
		}
	}

	if region == "" {
		region = storage.RegionFromEndpoint(endpoint)
	}

	answers := struct {
		AccessKey    string
		SecretKey    string
		Region       string
		Bucket       string
		UsePathStyle bool
	}{
		AccessKey:    accessKey,
		SecretKey:    secretKey,
		Region:       region,
		Bucket:       bucket,
		UsePathStyle: usePathStyle,
	}

	questions := []*survey.Question{
		{
			Name: "AccessKey",
			Prompt: &survey.Input{
				Message: "Access Key ID:",
				Default: accessKey,
			},
			Validate: survey.Required,
		},
		{
			Name: "SecretKey",
			Prompt: &survey.Password{
				Message: "Secret Access Key:",
			},
			Validate: survey.Required,
		},
		{
			Name: "Region",
			Prompt: &survey.Input{
				Message: "Region:",
				Default: region,
				Help:    "Signing region, auto-detected from the endpoint. 'auto' works for providers that ignore it.",
			},
			Validate: survey.Required,
		},
		{
			Name: "Bucket",
			Prompt: &survey.Input{
				Message: "Bucket name:",
				Default: "codex-sync",
			},
			Validate: survey.Required,
		},
		{
			Name: "UsePathStyle",
			Prompt: &survey.Confirm{
				Message: "Use path-style URLs (endpoint/bucket/key)?",
				Default: usePathStyle,
				Help:    "Enable for servers that don't resolve buckets as subdomains, e.g. Ceph RGW or MinIO without wildcard DNS. Leave off for Backblaze B2, Wasabi, DigitalOcean Spaces.",
			},
		},
	}

	if err := survey.Ask(questions, &answers); err != nil {
		return nil, err
	}

	return &storage.StorageConfig{
		Provider:        storage.ProviderS3,
		Bucket:          answers.Bucket,
		AccessKeyID:     answers.AccessKey,
		SecretAccessKey: answers.SecretKey,
		Region:          answers.Region,
		Endpoint:        storage.NormalizeEndpoint(endpoint),
		UsePathStyle:    answers.UsePathStyle,
	}, nil
}

func runGCSWizard(projectID, credentialsFile, bucket string) (*storage.StorageConfig, error) {
	fmt.Printf("  %sGoogle Cloud Storage Setup%s\n\n", colorBold, colorReset)
	printInfo("You need a GCS bucket and service account credentials.")
	fmt.Println()
	fmt.Printf("  %s1.%s Create bucket: %shttps://console.cloud.google.com/storage/create-bucket%s\n",
		colorCyan, colorReset, colorDim, colorReset)
	fmt.Printf("  %s2.%s Create service account: %shttps://console.cloud.google.com/iam-admin/serviceaccounts%s\n",
		colorCyan, colorReset, colorDim, colorReset)
	printInfo("   Grant 'Storage Object Admin' role to the service account")
	fmt.Println()

	answers := struct {
		ProjectID  string
		AuthMethod string
		Bucket     string
	}{
		ProjectID: projectID,
		Bucket:    bucket,
	}

	questions := []*survey.Question{
		{
			Name: "ProjectID",
			Prompt: &survey.Input{
				Message: "GCP Project ID:",
				Default: projectID,
			},
			Validate: survey.Required,
		},
		{
			Name: "AuthMethod",
			Prompt: &survey.Select{
				Message: "Authentication method:",
				Options: []string{
					"Application Default Credentials (requires: gcloud auth application-default login)",
					"Service Account JSON file",
				},
			},
		},
		{
			Name: "Bucket",
			Prompt: &survey.Input{
				Message: "Bucket name:",
				Default: "codex-sync",
			},
			Validate: survey.Required,
		},
	}

	if err := survey.Ask(questions, &answers); err != nil {
		return nil, err
	}

	cfg := &storage.StorageConfig{
		Provider:  storage.ProviderGCS,
		Bucket:    answers.Bucket,
		ProjectID: answers.ProjectID,
	}

	if strings.Contains(answers.AuthMethod, "Service Account") {
		var credPath string
		prompt := &survey.Input{
			Message: "Credentials JSON file path:",
			Help:    "Path to your service account JSON key file",
			Suggest: func(toComplete string) []string {
				files, _ := filepath.Glob(toComplete + "*")
				return files
			},
		}
		if err := survey.AskOne(prompt, &credPath, survey.WithValidator(func(ans interface{}) error {
			path := ans.(string)
			if path == "" {
				return fmt.Errorf("credentials file path is required")
			}
			// Expand ~ in path
			if len(path) > 0 && path[0] == '~' {
				home, _ := os.UserHomeDir()
				path = home + path[1:]
			}
			if _, err := os.Stat(path); os.IsNotExist(err) {
				return fmt.Errorf("file does not exist: %s", path)
			}
			return nil
		})); err != nil {
			return nil, err
		}
		cfg.CredentialsFile = credPath
	} else {
		cfg.UseDefaultCredentials = true
	}

	return cfg, nil
}

func runWebDAVWizard(webdavURL, username, password, pathPrefix string) (*storage.StorageConfig, error) {
	fmt.Printf("  %sWebDAV Setup (Nextcloud, ownCloud, etc.)%s\n\n", colorBold, colorReset)
	printInfo("You need a WebDAV server URL, username, and an app password.")
	fmt.Println()
	fmt.Printf("  %sNextcloud:%s Go to Settings → Security → Devices & sessions\n", colorCyan, colorReset)
	printInfo("  to create an app password (recommended over your account password)")
	fmt.Println()
	fmt.Printf("  %sURL format:%s https://cloud.example.com/remote.php/dav/files/USERNAME/\n", colorCyan, colorReset)
	fmt.Println()

	answers := struct {
		URL        string
		Username   string
		Password   string
		PathPrefix string
	}{
		URL:        webdavURL,
		Username:   username,
		Password:   password,
		PathPrefix: pathPrefix,
	}

	questions := []*survey.Question{
		{
			Name: "URL",
			Prompt: &survey.Input{
				Message: "WebDAV URL:",
				Default: webdavURL,
				Help:    "For Nextcloud: https://your-server/remote.php/dav/files/USERNAME/",
			},
			Validate: survey.Required,
		},
		{
			Name: "Username",
			Prompt: &survey.Input{
				Message: "Username:",
				Default: username,
			},
			Validate: survey.Required,
		},
		{
			Name: "Password",
			Prompt: &survey.Password{
				Message: "App password:",
				Help:    "Use an app-specific password, not your account password",
			},
		},
		{
			Name: "PathPrefix",
			Prompt: &survey.Input{
				Message: "Path prefix (subdirectory for sync data):",
				Default: func() string {
					if pathPrefix != "" {
						return pathPrefix
					}
					return "codex-sync"
				}(),
			},
			Validate: survey.Required,
		},
	}

	if err := survey.Ask(questions, &answers); err != nil {
		return nil, err
	}

	if answers.Password == "" && password != "" {
		answers.Password = password
	}
	if answers.Password == "" {
		return nil, fmt.Errorf("app password is required")
	}

	cfg := &storage.StorageConfig{
		Provider:       storage.ProviderWebDAV,
		Bucket:         answers.PathPrefix,
		WebDAVURL:      answers.URL,
		WebDAVUsername: answers.Username,
		WebDAVPassword: answers.Password,
		PathPrefix:     answers.PathPrefix,
	}

	return cfg, nil
}

func pushCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "push",
		Short: "Upload local changes to cloud storage",
		Long: `Encrypt and upload changed files from ~/.codex to cloud storage.

Files you deleted locally are reported but left in storage. Pass --force to
delete them remotely too; a remote copy another device changed since this one
last synced is still kept, and reported instead.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}

			syncer, err := sync.NewSyncer(cfg, quiet)
			if err != nil {
				return err
			}
			syncer.SetAllowRemoteDeletes(force)

			if !quiet {
				syncer.SetProgressFunc(func(event sync.ProgressEvent) {
					if event.Error != nil {
						fmt.Printf("\r%s✗%s %s: %v\n", colorYellow, colorReset, event.Path, event.Error)
						return
					}

					switch event.Action {
					case "scan":
						if event.Complete {
							fmt.Printf("\r%s✓%s No changes to push\n", colorGreen, colorReset)
						} else {
							fmt.Printf("%s⋯%s %s\n", colorDim, colorReset, event.Path)
						}
					case "upload":
						if event.Complete {
							// Final newline after progress
						} else {
							// Clear line and show progress
							progress := fmt.Sprintf("[%d/%d]", event.Current, event.Total)
							shortPath := util.TruncatePath(event.Path, 50)
							fmt.Printf("\r%s↑%s %s%s%s %s (%s)%s",
								colorCyan, colorReset,
								colorDim, progress, colorReset,
								shortPath, util.FormatSize(event.Size),
								strings.Repeat(" ", 10))
						}
					case "delete":
						shortPath := util.TruncatePath(event.Path, 50)
						fmt.Printf("\r%s✗%s [%d/%d] %s (deleted)%s\n",
							colorYellow, colorReset,
							event.Current, event.Total,
							shortPath,
							strings.Repeat(" ", 10))
					}
				})
			}

			ctx := context.Background()
			result, err := syncer.Push(ctx)
			if err != nil {
				return err
			}

			if !quiet {
				fmt.Println() // Clear the progress line

				if len(result.Uploaded) == 0 && len(result.Deleted) == 0 && len(result.Errors) == 0 {
					// Already printed "No changes"
				} else {
					// Summary
					var parts []string
					if len(result.Uploaded) > 0 {
						parts = append(parts, fmt.Sprintf("%s%d uploaded%s", colorGreen, len(result.Uploaded), colorReset))
					}
					if len(result.Deleted) > 0 {
						parts = append(parts, fmt.Sprintf("%s%d deleted%s", colorYellow, len(result.Deleted), colorReset))
					}
					if len(result.Errors) > 0 {
						parts = append(parts, fmt.Sprintf("%s%d failed%s", colorYellow, len(result.Errors), colorReset))
					}
					if len(parts) > 0 {
						fmt.Printf("%s✓%s Push complete: %s\n", colorGreen, colorReset, strings.Join(parts, ", "))
					}
				}
				printPendingDeletes(os.Stdout, result.PendingDeletes)
				printUnverifiedDeletes(os.Stdout, result.UnverifiedDeletes)
				printSuperseded(os.Stdout, len(result.Superseded))
				printRemoteTrashBatch(os.Stdout, result.TrashBatch, len(result.Deleted)+len(result.Superseded))
			}

			return reportSyncErrors(cmd, os.Stderr, result.Errors)
		},
	}

	cmd.Flags().BoolVar(&force, "force", false, "Also delete remote copies of files deleted locally")

	return cmd
}

// printPendingDeletes explains the local deletions push left alone. Deleting
// remote data is never the default: a stale checkout or a half-configured
// sync_paths would otherwise erase the copy every other device pulls from.
func printPendingDeletes(w io.Writer, pending []string) {
	if len(pending) == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "\n%s%d file(s) deleted locally are still in storage:%s\n", colorYellow, len(pending), colorReset)
	const shown = 10
	for i, p := range pending {
		if i == shown {
			_, _ = fmt.Fprintf(w, "  %s… and %d more%s\n", colorDim, len(pending)-shown, colorReset)
			break
		}
		_, _ = fmt.Fprintf(w, "  %s•%s %s\n", colorDim, colorReset, util.TruncatePath(p, 60))
	}
	_, _ = fmt.Fprintf(w, "  Run %scodex-sync push --force%s to delete them remotely too.\n", colorBold, colorReset)
}

// printSuperseded explains deletions the user did not cause: they are leftovers
// of releases that stored a session once per form.
func printSuperseded(w io.Writer, n int) {
	if n == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "\n%s✓%s Removed %d outdated duplicate(s) that earlier versions stored for compressed sessions.\n",
		colorGreen, colorReset, n)
}

// printUnverifiedDeletes names the remote objects removed without a revision
// to match against. Storage that reports no ETag leaves timestamps as the only
// evidence that no other device wrote the file first, which is worth saying out
// loud rather than presenting every delete as equally safe.
func printUnverifiedDeletes(w io.Writer, unverified []string) {
	if len(unverified) == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "\n%s%d file(s) were deleted remotely without a version check:%s\n",
		colorYellow, len(unverified), colorReset)
	const shown = 10
	for i, p := range unverified {
		if i == shown {
			_, _ = fmt.Fprintf(w, "  %s… and %d more%s\n", colorDim, len(unverified)-shown, colorReset)
			break
		}
		_, _ = fmt.Fprintf(w, "  %s•%s %s\n", colorDim, colorReset, util.TruncatePath(p, 60))
	}
	_, _ = fmt.Fprintf(w, "  Your storage reports no version for these objects, so a copy another\n")
	_, _ = fmt.Fprintf(w, "  device uploaded in the last moments may have been removed with them.\n")
}

// printRemoteTrashBatch points at the copies a forced push kept of everything
// it removed. The version checks that guard a delete can be defeated by a
// server that ignores preconditions, so the copies are what makes a wrong
// deletion recoverable — and they are only useful if the user knows they exist.
func printRemoteTrashBatch(w io.Writer, batch string, deleted int) {
	if batch == "" || deleted == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "\n%s✓%s Copies of the %d deleted file(s) are in %s%s%s/ on the remote.\n",
		colorGreen, colorReset, deleted, colorBold, sync.TrashPrefix+batch, colorReset)
	_, _ = fmt.Fprintf(w, "  %sThey stay until you remove them or a bucket lifecycle rule expires them.%s\n",
		colorDim, colorReset)
}

func pullCmd() *cobra.Command {
	var dryRun, force, noDelete, desktopRefresh bool
	var codexBin string

	cmd := &cobra.Command{
		Use:   "pull",
		Short: "Download remote changes from cloud storage",
		Long: `Download and decrypt changed files from cloud storage to ~/.codex.

On first pull with existing local files, you'll be prompted to confirm
before any files are overwritten. Use --dry-run to preview changes first.

Examples:
  codex-sync pull              # Pull with safety prompts
  codex-sync pull --dry-run    # Preview what would be changed
  codex-sync pull --force      # Skip confirmation prompts
  codex-sync pull --desktop    # Then make pulled threads visible in the desktop app`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}

			syncer, err := sync.NewSyncer(cfg, quiet)
			if err != nil {
				return err
			}
			syncer.SetNoDelete(noDelete)

			var desktopOpts desktop.Options
			if desktopRefresh {
				if desktopOpts, err = desktopOptions(codexBin, false, false); err != nil {
					return err
				}
			}
			// afterPull runs the desktop refresh once the pull itself succeeded.
			afterPull := func(err error) error {
				if !refreshAfterPull(err, desktopRefresh, dryRun, syncer.HasState()) {
					return err
				}
				return runDesktopRefresh(cmd, desktopOpts)
			}
			desktopHint := func() {
				if desktopRefresh && !quiet {
					fmt.Printf("%sThe desktop app would then be refreshed (quit it before the real pull).%s\n", colorDim, colorReset)
				}
			}

			ctx := context.Background()

			// Check for first pull with existing local files
			if !syncer.HasState() {
				hasExisting, err := hasExistingBaseFiles(cfg)
				if err != nil {
					return err
				}

				if hasExisting && !force {
					err := handleFirstPullWithExistingFiles(ctx, cmd, cfg, syncer, dryRun)
					if err == nil && dryRun {
						desktopHint()
					}
					return afterPull(err)
				}
			}

			// Handle dry-run for normal pulls
			if dryRun {
				err := showPullPreview(ctx, syncer)
				if err == nil {
					desktopHint()
				}
				return err
			}

			if !quiet {
				syncer.SetProgressFunc(func(event sync.ProgressEvent) {
					if event.Error != nil {
						fmt.Printf("\r%s✗%s %s: %v\n", colorYellow, colorReset, event.Path, event.Error)
						return
					}

					switch event.Action {
					case "scan":
						if event.Complete {
							fmt.Printf("\r%s✓%s Already up to date\n", colorGreen, colorReset)
						} else {
							fmt.Printf("%s⋯%s %s\n", colorDim, colorReset, event.Path)
						}
					case "download":
						if event.Complete {
							// Final newline after progress
						} else {
							// Clear line and show progress
							progress := fmt.Sprintf("[%d/%d]", event.Current, event.Total)
							shortPath := util.TruncatePath(event.Path, 50)
							fmt.Printf("\r%s↓%s %s%s%s %s (%s)%s",
								colorGreen, colorReset,
								colorDim, progress, colorReset,
								shortPath, util.FormatSize(event.Size),
								strings.Repeat(" ", 10))
						}
					case "conflict":
						fmt.Printf("\r%s⚠%s Conflict: %s (saved as .conflict)\n",
							colorYellow, colorReset, event.Path)
					}
				})
			}

			result, err := syncer.Pull(ctx)
			if err != nil {
				return err
			}

			if !quiet {
				fmt.Println() // Clear the progress line

				if len(result.Downloaded) == 0 && len(result.Merged) == 0 && len(result.Conflicts) == 0 && len(result.Errors) == 0 && len(result.Removed) == 0 && len(result.KeptLocal) == 0 {
					// Already printed "Already up to date"
				} else {
					// Summary
					var parts []string
					if len(result.Downloaded) > 0 {
						parts = append(parts, fmt.Sprintf("%s%d downloaded%s", colorGreen, len(result.Downloaded), colorReset))
					}
					if len(result.Merged) > 0 {
						parts = append(parts, fmt.Sprintf("%s%d merged%s", colorGreen, len(result.Merged), colorReset))
					}
					if len(result.Removed) > 0 {
						parts = append(parts, fmt.Sprintf("%s%d removed%s", colorYellow, len(result.Removed), colorReset))
					}
					if len(result.KeptLocal) > 0 {
						parts = append(parts, fmt.Sprintf("%s%d kept%s", colorYellow, len(result.KeptLocal), colorReset))
					}
					if len(result.Conflicts) > 0 {
						parts = append(parts, fmt.Sprintf("%s%d conflicts%s", colorYellow, len(result.Conflicts), colorReset))
					}
					if len(result.Errors) > 0 {
						parts = append(parts, fmt.Sprintf("%s%d failed%s", colorYellow, len(result.Errors), colorReset))
					}
					if len(parts) > 0 {
						fmt.Printf("%s✓%s Pull complete: %s\n", colorGreen, colorReset, strings.Join(parts, ", "))
					}

					if len(result.Conflicts) > 0 {
						fmt.Printf("\n%sConflicts (both local and remote changed):%s\n", colorYellow, colorReset)
						for _, c := range result.Conflicts {
							fmt.Printf("  %s•%s %s\n", colorYellow, colorReset, c)
						}
						fmt.Printf("\n%sLocal versions kept. Remote saved as .conflict files.%s\n", colorDim, colorReset)
						fmt.Printf("%sRun '%scodex-sync conflicts%s%s' to review and resolve.%s\n", colorDim, colorCyan, colorReset, colorDim, colorReset)
					}

					if len(result.Removed) > 0 {
						fmt.Printf("\n%sRemoved (vanished from remote; moved to %s):%s\n", colorDim, config.TrashDirPath(), colorReset)
						for _, p := range result.Removed {
							fmt.Printf("  %s-%s %s\n", colorYellow, colorReset, p)
						}
					}
					if len(result.KeptLocal) > 0 {
						fmt.Printf("\n%sKept (vanished from remote but changed locally):%s\n", colorDim, colorReset)
						for _, p := range result.KeptLocal {
							fmt.Printf("  %s•%s %s\n", colorYellow, colorReset, p)
						}
					}
				}
			}

			return afterPull(reportSyncErrors(cmd, os.Stderr, result.Errors))
		},
	}

	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Show what would be changed without making changes")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing files without confirmation")
	cmd.Flags().BoolVar(&noDelete, "no-delete", false, "Never remove local files that vanished from the remote")
	cmd.Flags().BoolVar(&desktopRefresh, "desktop", false, "After pulling, make the pulled threads visible in the ChatGPT desktop app (quit it first; see 'desktop refresh')")
	cmd.Flags().StringVar(&codexBin, "codex-bin", "", "Engine binary used by --desktop, ignored otherwise (default: $CODEX_BIN, the ChatGPT app's bundled engine, or codex on PATH; a different engine version may migrate every Codex database)")

	return cmd
}

func statusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show pending local changes",
		Long:  `Display files that have been added, modified, or deleted locally.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}

			syncer, err := sync.NewSyncer(cfg, quiet)
			if err != nil {
				return err
			}

			ctx := context.Background()
			changes, err := syncer.Status(ctx)
			if err != nil {
				return err
			}

			if len(changes) == 0 {
				fmt.Println("No local changes")
				return nil
			}

			fmt.Printf("%d change(s):\n\n", len(changes))

			var added, modified, deleted []sync.FileChange
			for _, c := range changes {
				switch c.Action {
				case "add":
					added = append(added, c)
				case "modify":
					modified = append(modified, c)
				case "delete":
					deleted = append(deleted, c)
				}
			}

			if len(added) > 0 {
				fmt.Println("New files:")
				for _, c := range added {
					fmt.Printf("  + %s (%s)\n", c.Path, util.FormatSize(c.LocalSize))
				}
				fmt.Println()
			}

			if len(modified) > 0 {
				fmt.Println("Modified files:")
				for _, c := range modified {
					fmt.Printf("  ~ %s (%s)\n", c.Path, util.FormatSize(c.LocalSize))
				}
				fmt.Println()
			}

			if len(deleted) > 0 {
				fmt.Println("Deleted files:")
				for _, c := range deleted {
					fmt.Printf("  - %s\n", c.Path)
				}
				fmt.Println()
			}

			state := syncer.GetState()
			if !state.LastPush.IsZero() {
				fmt.Printf("Last push: %s\n", state.LastPush.Format(time.RFC3339))
			}
			if !state.LastPull.IsZero() {
				fmt.Printf("Last pull: %s\n", state.LastPull.Format(time.RFC3339))
			}

			return nil
		},
	}
}

func diffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "diff",
		Short: "Show differences between local and remote",
		Long:  `Compare local ~/.codex with remote cloud storage.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}

			syncer, err := sync.NewSyncer(cfg, quiet)
			if err != nil {
				return err
			}

			ctx := context.Background()
			entries, err := syncer.Diff(ctx)
			if err != nil {
				return err
			}

			if len(entries) == 0 {
				fmt.Println("No files found")
				return nil
			}

			var localOnly, remoteOnly, modified, synced []sync.DiffEntry
			for _, e := range entries {
				switch e.Status {
				case "local_only":
					localOnly = append(localOnly, e)
				case "remote_only":
					remoteOnly = append(remoteOnly, e)
				case "modified":
					modified = append(modified, e)
				case "synced":
					synced = append(synced, e)
				}
			}

			if len(localOnly) > 0 {
				fmt.Printf("Local only (%d files):\n", len(localOnly))
				for _, e := range localOnly {
					fmt.Printf("  + %s (%s)\n", e.Path, util.FormatSize(e.LocalSize))
				}
				fmt.Println()
			}

			if len(remoteOnly) > 0 {
				fmt.Printf("Remote only (%d files):\n", len(remoteOnly))
				for _, e := range remoteOnly {
					fmt.Printf("  - %s (%s)\n", e.Path, util.FormatSize(e.RemoteSize))
				}
				fmt.Println()
			}

			if len(modified) > 0 {
				fmt.Printf("Modified (%d files):\n", len(modified))
				for _, e := range modified {
					fmt.Printf("  ~ %s (local: %s, remote: %s)\n", e.Path, util.FormatSize(e.LocalSize), util.FormatSize(e.RemoteSize))
				}
				fmt.Println()
			}

			fmt.Printf("Summary: %d synced, %d local only, %d remote only, %d modified\n",
				len(synced), len(localOnly), len(remoteOnly), len(modified))

			return nil
		},
	}
}

type conflictFile struct {
	ConflictPath string
	OriginalPath string
	Timestamp    string
}

func conflictsCmd() *cobra.Command {
	var listOnly bool
	var resolveAll string

	cmd := &cobra.Command{
		Use:   "conflicts",
		Short: "List and resolve sync conflicts",
		Long: `Find and resolve conflicts from sync operations.

When both local and remote files change, the remote version is saved
as a .conflict file. Use this command to review and resolve them.

Examples:
  codex-sync conflicts              # Interactive resolution
  codex-sync conflicts --list       # Just list conflicts
  codex-sync conflicts --keep local # Keep all local versions
  codex-sync conflicts --keep remote # Keep all remote versions`,
		RunE: func(cmd *cobra.Command, args []string) error {
			baseDir := config.BaseDir()

			// Find all .conflict files
			conflicts, err := findConflicts(baseDir)
			if err != nil {
				return err
			}

			if len(conflicts) == 0 {
				fmt.Printf("%s✓%s No conflicts found\n", colorGreen, colorReset)
				return nil
			}

			fmt.Printf("%sFound %d conflict(s):%s\n\n", colorYellow, len(conflicts), colorReset)

			for i, c := range conflicts {
				relOriginal, _ := filepath.Rel(baseDir, c.OriginalPath)
				fmt.Printf("  %s%d.%s %s\n", colorCyan, i+1, colorReset, relOriginal)
				fmt.Printf("     %sConflict from: %s%s\n", colorDim, c.Timestamp, colorReset)
			}
			fmt.Println()

			// List only mode
			if listOnly {
				return nil
			}

			// Load sync state to update after resolution
			state, err := sync.LoadState()
			if err != nil {
				return fmt.Errorf("failed to load sync state: %w", err)
			}

			// Batch resolve mode
			if resolveAll != "" {
				return batchResolveConflicts(conflicts, resolveAll, baseDir, state)
			}

			// Interactive mode
			return interactiveResolveConflicts(conflicts, baseDir, state)
		},
	}

	cmd.Flags().BoolVarP(&listOnly, "list", "l", false, "Only list conflicts, don't resolve")
	cmd.Flags().StringVar(&resolveAll, "keep", "", "Resolve all conflicts: 'local' or 'remote'")

	return cmd
}

func findConflicts(baseDir string) ([]conflictFile, error) {
	var conflicts []conflictFile

	err := filepath.Walk(baseDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // Skip errors
		}
		if info.IsDir() {
			return nil
		}

		// Look for .conflict. pattern
		if strings.Contains(filepath.Base(path), ".conflict.") {
			// Extract original path and timestamp
			// Format: filename.ext.conflict.20260208-095132
			parts := strings.Split(path, ".conflict.")
			if len(parts) == 2 {
				original := parts[0]
				// The local side of a session may exist only in compressed form.
				if rel, err := filepath.Rel(baseDir, original); err == nil {
					rel = sync.LogicalPath(filepath.ToSlash(rel))
					original = filepath.Join(baseDir, filepath.FromSlash(sync.PhysicalPath(baseDir, rel)))
				}
				conflicts = append(conflicts, conflictFile{
					ConflictPath: path,
					OriginalPath: original,
					Timestamp:    parts[1],
				})
			}
		}
		return nil
	})

	// Sort by timestamp (newest first)
	sort.Slice(conflicts, func(i, j int) bool {
		return conflicts[i].Timestamp > conflicts[j].Timestamp
	})

	return conflicts, err
}

// keepLocal resolves a conflict in favor of the local file. The sidecar holds
// the remote version, so its hash is what state must record: the next push then
// sees the local file as modified and publishes it, while the next pull sees
// nothing newer than what was just resolved and does not re-conflict.
func keepLocal(c conflictFile, baseDir string, state *sync.SyncState) error {
	remoteHash, err := hashContent(baseDir, c.ConflictPath)
	if err != nil {
		return err
	}
	if err := os.Remove(c.ConflictPath); err != nil {
		return err
	}
	return recordResolution(state, baseDir, c.OriginalPath, remoteHash)
}

// keepRemote resolves a conflict in favor of the remote version: the sidecar
// replaces the local file, and state records that content as already synced.
func keepRemote(c conflictFile, baseDir string, state *sync.SyncState) error {
	// The sidecar's own name says which form it is in, which for a session can
	// differ from the local file's.
	target, _, _ := strings.Cut(c.ConflictPath, ".conflict.")
	rel, err := filepath.Rel(baseDir, target)
	if err != nil {
		return err
	}
	if err := os.Rename(c.ConflictPath, target); err != nil {
		return err
	}
	if err := sync.RemoveOtherForm(baseDir, filepath.ToSlash(rel)); err != nil {
		return err
	}
	hash, err := hashContent(baseDir, target)
	if err != nil {
		return err
	}
	return recordResolution(state, baseDir, target, hash)
}

// hashContent hashes the file at path, decompressing a compressed session.
func hashContent(baseDir, path string) (string, error) {
	rel, err := filepath.Rel(baseDir, path)
	if err != nil {
		return "", err
	}
	return sync.HashContent(baseDir, filepath.ToSlash(rel))
}

// recordResolution stores hash as the last-synced content of originalPath and
// stamps it as uploaded now, so pull treats the remote as no newer than this
// resolution. Callers pass the hash of whatever the remote holds after resolving.
func recordResolution(state *sync.SyncState, baseDir, originalPath, hash string) error {
	relPath, err := filepath.Rel(baseDir, originalPath)
	if err != nil {
		return err
	}
	info, err := os.Stat(originalPath)
	if err != nil {
		return err
	}
	relPath = sync.LogicalPath(filepath.ToSlash(relPath))
	state.UpdateFile(relPath, info, hash)
	state.MarkUploaded(relPath)
	return nil
}

func batchResolveConflicts(conflicts []conflictFile, keep string, baseDir string, state *sync.SyncState) error {
	keep = strings.ToLower(keep)
	if keep != "local" && keep != "remote" {
		return fmt.Errorf("--keep must be 'local' or 'remote'")
	}

	resolved := 0
	for _, c := range conflicts {
		if keep == "local" {
			if err := keepLocal(c, baseDir, state); err != nil {
				fmt.Printf("%s✗%s Failed to keep local %s: %v\n", colorYellow, colorReset, filepath.Base(c.OriginalPath), err)
				continue
			}
			fmt.Printf("%s✓%s Kept local: %s\n", colorGreen, colorReset, filepath.Base(c.OriginalPath))
		} else {
			if err := keepRemote(c, baseDir, state); err != nil {
				fmt.Printf("%s✗%s Failed to keep remote %s: %v\n", colorYellow, colorReset, filepath.Base(c.OriginalPath), err)
				continue
			}
			fmt.Printf("%s✓%s Kept remote: %s\n", colorGreen, colorReset, filepath.Base(c.OriginalPath))
		}
		resolved++
	}

	// Save updated state
	if resolved > 0 {
		if err := state.Save(); err != nil {
			fmt.Printf("%s⚠%s Warning: failed to save state: %v\n", colorYellow, colorReset, err)
		}
	}

	fmt.Printf("\n%s✓%s Resolved %d conflict(s)\n", colorGreen, colorReset, resolved)
	return nil
}

func interactiveResolveConflicts(conflicts []conflictFile, baseDir string, state *sync.SyncState) error {
	reader := bufio.NewReader(os.Stdin)

	fmt.Println("For each conflict, choose how to resolve:")
	fmt.Printf("  %s[l]%s Keep local  %s[r]%s Keep remote  %s[d]%s Show diff  %s[s]%s Skip  %s[q]%s Quit\n\n",
		colorCyan, colorReset,
		colorCyan, colorReset,
		colorCyan, colorReset,
		colorCyan, colorReset,
		colorCyan, colorReset)

	resolved := 0
	for i, c := range conflicts {
		relOriginal, _ := filepath.Rel(baseDir, c.OriginalPath)

		// Get file sizes for context
		localInfo, _ := os.Stat(c.OriginalPath)
		conflictInfo, _ := os.Stat(c.ConflictPath)

		localSize := int64(0)
		conflictSize := int64(0)
		if localInfo != nil {
			localSize = localInfo.Size()
		}
		if conflictInfo != nil {
			conflictSize = conflictInfo.Size()
		}

		fmt.Printf("%s[%d/%d]%s %s\n", colorCyan, i+1, len(conflicts), colorReset, relOriginal)
		fmt.Printf("        Local: %s  |  Remote: %s  |  Conflict from: %s\n",
			util.FormatSize(localSize), util.FormatSize(conflictSize), c.Timestamp)

	promptLoop:
		for {
			fmt.Printf("        %sResolve [l/r/d/s/q]:%s ", colorDim, colorReset)
			input, _ := reader.ReadString('\n')
			input = strings.TrimSpace(strings.ToLower(input))

			switch input {
			case "l", "local":
				if err := keepLocal(c, baseDir, state); err != nil {
					fmt.Printf("        %s✗%s Error: %v\n", colorYellow, colorReset, err)
				} else {
					fmt.Printf("        %s✓%s Kept local version\n\n", colorGreen, colorReset)
					resolved++
				}
				break promptLoop

			case "r", "remote":
				if err := keepRemote(c, baseDir, state); err != nil {
					fmt.Printf("        %s✗%s Error: %v\n", colorYellow, colorReset, err)
				} else {
					fmt.Printf("        %s✓%s Replaced with remote version\n\n", colorGreen, colorReset)
					resolved++
				}
				break promptLoop

			case "d", "diff":
				// Show diff
				local, dropLocal := plainCopy(baseDir, c.OriginalPath)
				remote, dropRemote := plainCopy(baseDir, c.ConflictPath)
				showDiff(local, remote)
				dropLocal()
				dropRemote()

			case "s", "skip":
				fmt.Printf("        %s→%s Skipped\n\n", colorDim, colorReset)
				break promptLoop

			case "q", "quit":
				// Save state before quitting if any conflicts were resolved
				if resolved > 0 {
					if err := state.Save(); err != nil {
						fmt.Printf("%s⚠%s Warning: failed to save state: %v\n", colorYellow, colorReset, err)
					}
				}
				fmt.Printf("\n%s✓%s Resolved %d of %d conflict(s)\n", colorGreen, colorReset, resolved, len(conflicts))
				return nil

			default:
				fmt.Printf("        %sInvalid choice. Use l/r/d/s/q%s\n", colorDim, colorReset)
			}
		}
	}

	// Save updated state
	if resolved > 0 {
		if err := state.Save(); err != nil {
			fmt.Printf("%s⚠%s Warning: failed to save state: %v\n", colorYellow, colorReset, err)
		}
	}

	fmt.Printf("%s✓%s Resolved %d of %d conflict(s)\n", colorGreen, colorReset, resolved, len(conflicts))
	return nil
}

// plainCopy returns a readable version of path: the file itself, or a temporary
// decompressed copy when it is a compressed session. Transcripts can contain
// secrets, so the caller must run cleanup when done.
func plainCopy(baseDir, path string) (readable string, cleanup func()) {
	keep := func() {}
	if !strings.Contains(filepath.Base(path), ".jsonl.zst") {
		return path, keep
	}
	rel, err := filepath.Rel(baseDir, path)
	if err != nil {
		return path, keep
	}
	data, err := sync.ReadContent(baseDir, sync.LogicalPath(filepath.ToSlash(rel)))
	if err != nil {
		return path, keep
	}
	tmp, err := os.CreateTemp("", "codex-sync-diff-*.jsonl") // created 0600
	if err != nil {
		return path, keep
	}
	remove := func() { _ = os.Remove(tmp.Name()) }
	_, writeErr := tmp.Write(data)
	if err := tmp.Close(); err != nil || writeErr != nil {
		remove()
		return path, keep
	}
	return tmp.Name(), remove
}

func showDiff(localPath, conflictPath string) {
	// Try to use diff command
	cmd := exec.Command("diff", "-u", "--color=always", localPath, conflictPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	fmt.Println()
	fmt.Printf("        %s--- Local%s\n", colorGreen, colorReset)
	fmt.Printf("        %s+++ Remote (conflict)%s\n", colorCyan, colorReset)
	fmt.Println()

	if err := cmd.Run(); err != nil {
		// diff returns exit code 1 when files differ, which is expected
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			// Files differ, this is normal
		} else {
			// diff failed, or is not installed (Windows has none)
			fmt.Printf("        %sCould not run diff command%s\n", colorDim, colorReset)

			// Fall back to showing file sizes
			localInfo, _ := os.Stat(localPath)
			conflictInfo, _ := os.Stat(conflictPath)
			if localInfo != nil && conflictInfo != nil {
				fmt.Printf("        Local:  %s (%s)\n", localPath, util.FormatSize(localInfo.Size()))
				fmt.Printf("        Remote: %s (%s)\n", conflictPath, util.FormatSize(conflictInfo.Size()))
			}
		}
	}
	fmt.Println()
}

func resetCmd() *cobra.Command {
	var clearRemote, clearLocal, force bool

	cmd := &cobra.Command{
		Use:   "reset",
		Short: "Reset codex-sync (clear data and start fresh)",
		Long: `Reset codex-sync configuration and optionally clear remote data.

Use this if you forgot your passphrase or want to start fresh. A reset
removes ~/.codex-sync/config.yaml, age-key.txt and state.json; it never
touches ~/.codex or the files an earlier pull moved to ~/.codex-sync/trash/.

Examples:
  codex-sync reset            # Remove local config, key and sync state
  codex-sync reset --remote   # Also delete all files from cloud storage`,
		RunE: func(cmd *cobra.Command, args []string) error {
			reader := bufio.NewReader(os.Stdin)

			fmt.Println()
			printWarning("This will reset codex-sync:")
			fmt.Println()

			if clearRemote {
				fmt.Printf("  %s•%s Delete ALL files from cloud storage bucket\n", colorYellow, colorReset)
			}
			if clearLocal {
				fmt.Printf("  %s•%s Clear local sync state\n", colorYellow, colorReset)
			}
			fmt.Printf("  %s•%s Delete local config, encryption key and sync state\n", colorYellow, colorReset)
			fmt.Printf("  %s•%s Removed files kept in ~/.codex-sync/trash/ are NOT touched\n", colorYellow, colorReset)
			fmt.Println()

			if !force {
				fmt.Printf("%sType 'reset' to confirm:%s ", colorYellow, colorReset)
				confirm, _ := reader.ReadString('\n')
				if strings.TrimSpace(confirm) != "reset" {
					fmt.Println("Aborted.")
					return nil
				}
				fmt.Println()
			}

			// Clear remote if requested
			if clearRemote {
				fmt.Printf("%s⋯%s Deleting remote files...\n", colorDim, colorReset)

				cfg, err := config.Load()
				if err != nil {
					printWarning("Could not load config: " + err.Error())
				} else {
					storageCfg := cfg.GetStorageConfig()
					store, err := storage.New(storageCfg)
					if err != nil {
						printWarning("Could not connect to storage: " + err.Error())
					} else {
						ctx := context.Background()
						objects, err := store.List(ctx, "")
						if err != nil {
							printWarning("Could not list objects: " + err.Error())
						} else {
							deleted := 0
							for _, obj := range objects {
								if err := store.Delete(ctx, obj.Key); err != nil {
									printWarning("Failed to delete " + obj.Key)
								} else {
									deleted++
								}
							}
							printSuccess(fmt.Sprintf("Deleted %d files from storage", deleted))
						}
					}
				}
			}

			// Clear local state if requested
			if clearLocal {
				statePath := config.StateFilePath()
				if err := os.Remove(statePath); err != nil && !os.IsNotExist(err) {
					printWarning("Could not remove state file: " + err.Error())
				} else {
					printSuccess("Cleared local sync state")
				}
			}

			// Always clear config, key and state — file by file, so the trash
			// directory (copies pull moved out of the Codex home) survives.
			removed, err := resetLocalFiles(config.ConfigDirPath())
			if err != nil {
				return err
			}
			for _, p := range removed {
				printSuccess("Removed " + p)
			}

			fmt.Println()
			printSuccess("Reset complete!")
			fmt.Println()
			printInfo("Run 'codex-sync init' to set up again with a new passphrase.")
			fmt.Println()

			return nil
		},
	}

	cmd.Flags().BoolVar(&clearRemote, "remote", false, "Delete all files from cloud storage bucket")
	cmd.Flags().BoolVar(&clearLocal, "local", false, "Clear local sync state (every reset already does; kept for compatibility)")
	cmd.Flags().BoolVar(&force, "force", false, "Skip confirmation prompt")

	return cmd
}

// resetLocalFiles removes codex-sync's own files (config, key, state) from
// configDir one at a time rather than deleting the directory, so trash/ — the
// copies pull moved out of the Codex home — is never touched. Missing files
// are not an error. Returns the paths it removed.
func resetLocalFiles(configDir string) ([]string, error) {
	var removed []string
	for _, name := range []string{config.ConfigFile, config.AgeKeyFile, config.StateFile} {
		path := filepath.Join(configDir, name)
		if err := os.Remove(path); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, fmt.Errorf("failed to remove %s: %w", path, err)
		}
		removed = append(removed, path)
	}
	return removed, nil
}

// GitHubRelease represents a GitHub release from the API
type GitHubRelease struct {
	TagName string `json:"tag_name"`
	Name    string `json:"name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func updateCmd() *cobra.Command {
	var checkOnly bool

	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update codex-sync to the latest version",
		Long: `Check for updates and automatically download the latest version.

Examples:
  codex-sync update          # Update to latest version
  codex-sync update --check  # Only check for updates, don't install`,
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Printf("%s⋯%s Checking for updates...\n", colorDim, colorReset)

			// Get latest release from GitHub
			release, err := getLatestRelease()
			if err != nil {
				if errors.Is(err, errNoReleases) {
					fmt.Printf("%sNo published releases yet.%s Update from source:\n  git pull && make build && make install\n", colorYellow, colorReset)
					return nil
				}
				return fmt.Errorf("failed to check for updates: %w", err)
			}

			latestVersion := strings.TrimPrefix(release.TagName, "v")
			currentVersion := strings.TrimPrefix(version, "v")

			if latestVersion == currentVersion {
				fmt.Printf("%s✓%s Already up to date (v%s)\n", colorGreen, colorReset, currentVersion)
				return nil
			}

			// Compare versions (simple string comparison works for semver)
			if util.CompareVersions(currentVersion, latestVersion) >= 0 {
				fmt.Printf("%s✓%s Already up to date (v%s)\n", colorGreen, colorReset, currentVersion)
				return nil
			}

			fmt.Printf("%s↑%s New version available: %sv%s%s → %sv%s%s\n",
				colorCyan, colorReset,
				colorDim, currentVersion, colorReset,
				colorGreen, latestVersion, colorReset)

			if checkOnly {
				fmt.Printf("\n%sRun 'codex-sync update' to install%s\n", colorDim, colorReset)
				return nil
			}

			// Find the right asset for this OS/arch
			assetName := util.GetBinaryName(latestVersion)
			var downloadURL string
			for _, asset := range release.Assets {
				if asset.Name == assetName {
					downloadURL = asset.BrowserDownloadURL
					break
				}
			}

			if downloadURL == "" {
				return fmt.Errorf("no binary available for %s/%s", runtime.GOOS, runtime.GOARCH)
			}

			fmt.Printf("%s⋯%s Downloading %s...\n", colorDim, colorReset, assetName)

			// Download the new binary
			newBinary, err := downloadBinary(downloadURL)
			if err != nil {
				return fmt.Errorf("failed to download update: %w", err)
			}

			// Verify against the release's published checksums
			if err := verifyChecksum(release, assetName, newBinary); err != nil {
				return fmt.Errorf("refusing to install update: %w", err)
			}

			// Get current executable path
			execPath, err := os.Executable()
			if err != nil {
				return fmt.Errorf("failed to get executable path: %w", err)
			}
			execPath, err = filepath.EvalSymlinks(execPath)
			if err != nil {
				return fmt.Errorf("failed to resolve executable path: %w", err)
			}

			// Replace the current binary
			fmt.Printf("%s⋯%s Installing update...\n", colorDim, colorReset)
			if err := replaceBinary(execPath, newBinary); err != nil {
				return fmt.Errorf("failed to install update: %w", err)
			}

			fmt.Printf("%s✓%s Updated to v%s\n", colorGreen, colorReset, latestVersion)
			fmt.Printf("\n%sRestart codex-sync to use the new version%s\n", colorDim, colorReset)

			return nil
		},
	}

	cmd.Flags().BoolVar(&checkOnly, "check", false, "Only check for updates, don't install")

	return cmd
}

// githubRepo is where codex-sync publishes releases (update/changelog read from it).
const githubRepo = "d-jiao/codex-sync"

var errNoReleases = errors.New("no published releases yet")

func latestReleaseURL() string {
	return "https://api.github.com/repos/" + githubRepo + "/releases/latest"
}

func releasesURL(limit int) string {
	return fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=%d", githubRepo, limit)
}

func getLatestRelease() (*GitHubRelease, error) {
	url := latestReleaseURL()

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	req.Header.Set("User-Agent", "codex-sync/"+version)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, errNoReleases
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned status %d", resp.StatusCode)
	}

	var release GitHubRelease
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return nil, err
	}

	return &release, nil
}

// verifyChecksum validates the downloaded binary against the checksums.txt
// asset published with the release. Releases predating checksum publication
// warn instead of failing; once checksums.txt is present, a missing entry or
// a mismatch aborts the update.
func verifyChecksum(release *GitHubRelease, assetName string, data []byte) error {
	var checksumsURL string
	for _, asset := range release.Assets {
		if asset.Name == "checksums.txt" {
			checksumsURL = asset.BrowserDownloadURL
			break
		}
	}
	if checksumsURL == "" {
		fmt.Printf("%s!%s Release has no checksums.txt; skipping integrity verification\n", colorYellow, colorReset)
		return nil
	}

	body, err := downloadBinary(checksumsURL)
	if err != nil {
		return fmt.Errorf("failed to download checksums.txt: %w", err)
	}

	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])

	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		// sha256sum format: "<hash>  <filename>" ("*" prefix = binary mode)
		if strings.TrimPrefix(fields[1], "*") != assetName {
			continue
		}
		if !strings.EqualFold(fields[0], got) {
			return fmt.Errorf("sha256 mismatch for %s: release lists %s, downloaded %s", assetName, fields[0], got)
		}
		fmt.Printf("%s✓%s Checksum verified\n", colorGreen, colorReset)
		return nil
	}
	return fmt.Errorf("checksums.txt has no entry for %s", assetName)
}

// maxBinarySize is the maximum allowed size for update binary downloads (200MB).
// This prevents downloading excessively large files during update.
const maxBinarySize = 200 * 1024 * 1024

func downloadBinary(url string) ([]byte, error) {
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download failed with status %d", resp.StatusCode)
	}

	// Limit download size to prevent downloading excessively large files
	limited := io.LimitReader(resp.Body, maxBinarySize+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBinarySize {
		return nil, fmt.Errorf("binary exceeds maximum size of %d bytes", maxBinarySize)
	}

	return data, nil
}

func replaceBinary(execPath string, newBinary []byte) error {
	// Write to a temporary file first
	tmpPath := execPath + ".new"
	if err := os.WriteFile(tmpPath, newBinary, 0755); err != nil {
		return fmt.Errorf("failed to write new binary: %w", err)
	}

	// Backup current binary
	backupPath := execPath + ".old"
	if err := os.Rename(execPath, backupPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to backup current binary: %w", err)
	}

	// Move new binary into place
	if err := os.Rename(tmpPath, execPath); err != nil {
		// Try to restore backup (ignore error, we're already failing)
		_ = os.Rename(backupPath, execPath)
		return fmt.Errorf("failed to install new binary: %w", err)
	}

	// Remove backup
	_ = os.Remove(backupPath)

	return nil
}

// verifyKeyMatchesRemote checks if the encryption key can decrypt existing remote files.
// Returns nil if no files exist or if decryption succeeds.
// Returns an error if files exist but cannot be decrypted with the current key.
func verifyKeyMatchesRemote(ctx context.Context, store storage.Storage, keyPath string) error {
	// List remote files
	objects, err := store.List(ctx, "")
	if err != nil || len(objects) == 0 {
		return nil // No files to verify, or error listing (will fail later anyway)
	}

	// Find a small file to test with (prefer smaller files for faster verification)
	var testObj storage.ObjectInfo
	for _, obj := range objects {
		if obj.Size > 0 && obj.Size < 10000 { // Pick a small file under 10KB
			testObj = obj
			break
		}
	}
	if testObj.Key == "" && len(objects) > 0 {
		testObj = objects[0] // Fallback to first file
	}
	if testObj.Key == "" {
		return nil // No suitable file found
	}

	// Download the test file
	encrypted, err := store.Download(ctx, testObj.Key)
	if err != nil {
		return nil // Download failed, will fail later during pull
	}

	// Try to decrypt with current key
	enc, err := crypto.NewEncryptor(keyPath)
	if err != nil {
		return fmt.Errorf("failed to load encryption key: %w", err)
	}

	_, err = enc.Decrypt(encrypted)
	if err != nil {
		return fmt.Errorf("key_mismatch: cannot decrypt remote files with current key")
	}

	return nil
}

// keyMismatchAction represents the user's choice when a key mismatch is detected
type keyMismatchAction int

const (
	actionRetryPassphrase keyMismatchAction = iota
	actionClearRemote
	actionAbort
)

// handleKeyMismatch displays a helpful error message and prompts the user for action
func handleKeyMismatch() (keyMismatchAction, error) {
	fmt.Println()
	printWarning("Cannot decrypt existing remote files!")
	fmt.Println()
	printInfo("The bucket contains files encrypted with a different key.")
	printInfo("This happens when:")
	printInfo("  - You used a different passphrase on another device")
	printInfo("  - You previously set up with a random key (not passphrase)")
	fmt.Println()

	prompt := &survey.Select{
		Message: "What would you like to do?",
		Options: []string{
			"Try a different passphrase",
			"Clear remote files and start fresh (your local ~/.codex will be pushed)",
			"Abort setup",
		},
	}
	var choice int
	if err := survey.AskOne(prompt, &choice); err != nil {
		return actionAbort, err
	}

	switch choice {
	case 0:
		return actionRetryPassphrase, nil
	case 1:
		return actionClearRemote, nil
	default:
		return actionAbort, nil
	}
}

// clearRemoteStorage deletes all files from the remote storage bucket
func clearRemoteStorage(ctx context.Context, store storage.Storage) error {
	objects, err := store.List(ctx, "")
	if err != nil {
		return fmt.Errorf("failed to list remote files: %w", err)
	}

	if len(objects) == 0 {
		return nil
	}

	keys := make([]string, len(objects))
	for i, obj := range objects {
		keys[i] = obj.Key
	}

	return store.DeleteBatch(ctx, keys)
}

// hasExistingBaseFiles checks if ~/.codex has any files that would be synced
func hasExistingBaseFiles(cfg *config.Config) (bool, error) {
	baseDir := config.BaseDir()
	if _, err := os.Stat(baseDir); os.IsNotExist(err) {
		return false, nil
	}

	files, err := sync.GetLocalFiles(baseDir, cfg.GetEffectiveSyncPaths(), cfg.IsExcluded)
	if err != nil {
		return false, err
	}

	return len(files) > 0, nil
}

// handleFirstPullWithExistingFiles handles the case where the user is pulling
// for the first time but already has local files that could be overwritten
func handleFirstPullWithExistingFiles(ctx context.Context, cmd *cobra.Command, cfg *config.Config, syncer *sync.Syncer, dryRun bool) error {
	// Get preview of what would happen
	preview, err := syncer.PreviewPull(ctx)
	if err != nil {
		return fmt.Errorf("failed to preview pull: %w", err)
	}

	// If nothing would be affected, proceed normally. Merges count: a first
	// pull whose only work is unioning session_index.jsonl or history.jsonl
	// must still run rather than report "up to date".
	if len(preview.WouldOverwrite) == 0 && len(preview.WouldDownload) == 0 && len(preview.WouldConflict) == 0 && len(preview.WouldMerge) == 0 {
		if !quiet {
			fmt.Printf("%s✓%s Already up to date\n", colorGreen, colorReset)
		}
		return nil
	}

	// Show warning
	fmt.Println()
	printWarning("Local ~/.codex already has files that would be affected:")
	fmt.Println()

	// Show files that would be overwritten
	for _, f := range preview.WouldOverwrite {
		localTime := f.LocalTime.Format("2006-01-02")
		remoteTime := f.RemoteTime.Format("2006-01-02")
		fmt.Printf("  %sOVERWRITE%s  %s\n", colorYellow, colorReset, f.Path)
		fmt.Printf("            %s(local: %s, remote: %s)%s\n", colorDim, localTime, remoteTime, colorReset)
	}

	// Show files that would be downloaded (new)
	for _, f := range preview.WouldDownload {
		fmt.Printf("  %sNEW%s        %s\n", colorGreen, colorReset, f.Path)
	}

	// Show shared index files that would be unioned with the local copy
	for _, f := range preview.WouldMerge {
		fmt.Printf("  %sMERGE%s      %s %s(union of local and remote)%s\n", colorGreen, colorReset, f.Path, colorDim, colorReset)
	}

	// Show files that would be kept
	for _, f := range preview.WouldKeep {
		fmt.Printf("  %sKEEP%s       %s %s(local newer)%s\n", colorCyan, colorReset, f.Path, colorDim, colorReset)
	}

	// Show local-only files
	for _, f := range preview.LocalOnlyFiles {
		fmt.Printf("  %sKEEP%s       %s %s(local only)%s\n", colorCyan, colorReset, f.Path, colorDim, colorReset)
	}

	// Show conflicts
	for _, f := range preview.WouldConflict {
		fmt.Printf("  %sCONFLICT%s   %s %s(both changed)%s\n", colorYellow, colorReset, f.Path, colorDim, colorReset)
	}

	fmt.Println()

	// If dry-run, stop here
	if dryRun {
		fmt.Printf("%sDry run complete. No changes were made.%s\n", colorDim, colorReset)
		fmt.Printf("%sRun 'codex-sync pull' to apply changes, or 'codex-sync pull --force' to skip this prompt.%s\n", colorDim, colorReset)
		return nil
	}

	// Ask user what to do
	prompt := &survey.Select{
		Message: "How would you like to proceed?",
		Options: []string{
			"Backup existing files, then pull (recommended)",
			"Overwrite without backup",
			"Abort",
		},
	}
	var choice int
	if err := survey.AskOne(prompt, &choice); err != nil {
		return err
	}

	switch choice {
	case 0:
		// Backup and proceed
		backupDir, err := createBackup(syncer.SyncPaths(), cfg.IsExcluded)
		if err != nil {
			return fmt.Errorf("failed to create backup: %w", err)
		}
		printSuccess("Backup created: " + backupDir)
		fmt.Println()
		return executePull(ctx, cmd, syncer)

	case 1:
		// Proceed without backup
		fmt.Println()
		return executePull(ctx, cmd, syncer)

	default:
		// Abort
		fmt.Println("  Aborted.")
		return nil
	}
}

// createBackup copies the syncable files of the current ~/.codex directory
// into a timestamped sibling directory. excludeFn is the configured exclusion
// test; it keeps identity files, databases and other hard-excluded paths out
// of the backup when sync_paths names a parent directory. It may be nil.
func createBackup(syncPaths []string, excludeFn func(string) bool) (string, error) {
	baseDir := config.BaseDir()
	timestamp := time.Now().Format("20060102-150405")
	backupDir := baseDir + ".backup." + timestamp

	// Create backup directory
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		return "", fmt.Errorf("failed to create backup directory: %w", err)
	}

	// Copy all syncable files to backup
	files, err := sync.GetLocalFiles(baseDir, syncPaths, excludeFn)
	if err != nil {
		return "", fmt.Errorf("failed to list files: %w", err)
	}

	for relPath := range files {
		srcPath := filepath.Join(baseDir, relPath)
		dstPath := filepath.Join(backupDir, relPath)

		// Ensure destination directory exists
		dstDir := filepath.Dir(dstPath)
		if err := os.MkdirAll(dstDir, 0700); err != nil {
			return "", fmt.Errorf("failed to create directory %s: %w", dstDir, err)
		}

		// Copy file
		data, err := os.ReadFile(srcPath)
		if err != nil {
			return "", fmt.Errorf("failed to read %s: %w", relPath, err)
		}

		if err := os.WriteFile(dstPath, data, 0600); err != nil {
			return "", fmt.Errorf("failed to write %s: %w", relPath, err)
		}
	}

	return backupDir, nil
}

// showPullPreview shows what would happen during a pull without making changes
func showPullPreview(ctx context.Context, syncer *sync.Syncer) error {
	preview, err := syncer.PreviewPull(ctx)
	if err != nil {
		return fmt.Errorf("failed to preview pull: %w", err)
	}

	// If nothing would happen
	total := len(preview.WouldDownload) + len(preview.WouldOverwrite) + len(preview.WouldConflict) + len(preview.WouldMerge) + len(preview.WouldRemove)
	if total == 0 {
		fmt.Printf("%s✓%s Already up to date (dry run)\n", colorGreen, colorReset)
		return nil
	}

	fmt.Println()
	fmt.Printf("%sDry run - no changes will be made:%s\n\n", colorBold, colorReset)

	// Show files that would be downloaded (new)
	if len(preview.WouldDownload) > 0 {
		fmt.Printf("Would download (%d new files):\n", len(preview.WouldDownload))
		for _, f := range preview.WouldDownload {
			fmt.Printf("  %s+%s %s (%s)\n", colorGreen, colorReset, f.Path, util.FormatSize(f.RemoteSize))
		}
		fmt.Println()
	}

	if len(preview.WouldMerge) > 0 {
		fmt.Printf("Would merge (%d shared index files, union of local and remote):\n", len(preview.WouldMerge))
		for _, f := range preview.WouldMerge {
			fmt.Printf("  %s∪%s %s\n", colorGreen, colorReset, f.Path)
		}
		fmt.Println()
	}

	// Show files that would be overwritten
	if len(preview.WouldOverwrite) > 0 {
		fmt.Printf("Would overwrite (%d files):\n", len(preview.WouldOverwrite))
		for _, f := range preview.WouldOverwrite {
			fmt.Printf("  %s~%s %s (local: %s, remote: %s)\n",
				colorYellow, colorReset, f.Path,
				util.FormatSize(f.LocalSize), util.FormatSize(f.RemoteSize))
		}
		fmt.Println()
	}

	// Show files that would conflict
	if len(preview.WouldConflict) > 0 {
		fmt.Printf("Would create conflicts (%d files):\n", len(preview.WouldConflict))
		for _, f := range preview.WouldConflict {
			fmt.Printf("  %s!%s %s (both local and remote changed)\n", colorYellow, colorReset, f.Path)
		}
		fmt.Println()
	}

	// Show files that would be kept
	if len(preview.WouldKeep) > 0 {
		fmt.Printf("Would keep local (%d files newer locally):\n", len(preview.WouldKeep))
		for _, f := range preview.WouldKeep {
			fmt.Printf("  %s=%s %s\n", colorDim, colorReset, f.Path)
		}
		fmt.Println()
	}

	if len(preview.WouldRemove) > 0 {
		fmt.Printf("Would remove (%d files vanished from remote; moved to %s):\n", len(preview.WouldRemove), config.TrashDirPath())
		for _, f := range preview.WouldRemove {
			fmt.Printf("  %s-%s %s (%s)\n", colorYellow, colorReset, f.Path, util.FormatSize(f.LocalSize))
		}
		fmt.Println()
	}
	if len(preview.WouldKeepLocal) > 0 {
		fmt.Printf("Would keep (%d files vanished from remote but changed locally):\n", len(preview.WouldKeepLocal))
		for _, f := range preview.WouldKeepLocal {
			fmt.Printf("  %s•%s %s\n", colorYellow, colorReset, f.Path)
		}
		fmt.Println()
	}

	// Summary
	fmt.Printf("%sSummary:%s %d would download, %d would overwrite, %d conflicts, %d unchanged\n",
		colorBold, colorReset,
		len(preview.WouldDownload),
		len(preview.WouldOverwrite),
		len(preview.WouldConflict),
		len(preview.WouldKeep))
	fmt.Println()
	fmt.Printf("%sRun 'codex-sync pull' to apply these changes.%s\n", colorDim, colorReset)

	return nil
}

// executePull performs the actual pull operation with progress output
func executePull(ctx context.Context, cmd *cobra.Command, syncer *sync.Syncer) error {
	if !quiet {
		syncer.SetProgressFunc(func(event sync.ProgressEvent) {
			if event.Error != nil {
				fmt.Printf("\r%s✗%s %s: %v\n", colorYellow, colorReset, event.Path, event.Error)
				return
			}

			switch event.Action {
			case "scan":
				if event.Complete {
					fmt.Printf("\r%s✓%s Already up to date\n", colorGreen, colorReset)
				} else {
					fmt.Printf("%s⋯%s %s\n", colorDim, colorReset, event.Path)
				}
			case "download":
				if event.Complete {
					// Final newline after progress
				} else {
					progress := fmt.Sprintf("[%d/%d]", event.Current, event.Total)
					shortPath := util.TruncatePath(event.Path, 50)
					fmt.Printf("\r%s↓%s %s%s%s %s (%s)%s",
						colorGreen, colorReset,
						colorDim, progress, colorReset,
						shortPath, util.FormatSize(event.Size),
						strings.Repeat(" ", 10))
				}
			case "conflict":
				fmt.Printf("\r%s⚠%s Conflict: %s (saved as .conflict)\n",
					colorYellow, colorReset, event.Path)
			}
		})
	}

	result, err := syncer.Pull(ctx)
	if err != nil {
		return err
	}

	if !quiet {
		fmt.Println()

		if len(result.Downloaded) == 0 && len(result.Merged) == 0 && len(result.Conflicts) == 0 && len(result.Errors) == 0 && len(result.Removed) == 0 && len(result.KeptLocal) == 0 {
			// Already printed "Already up to date"
		} else {
			var parts []string
			if len(result.Downloaded) > 0 {
				parts = append(parts, fmt.Sprintf("%s%d downloaded%s", colorGreen, len(result.Downloaded), colorReset))
			}
			if len(result.Merged) > 0 {
				parts = append(parts, fmt.Sprintf("%s%d merged%s", colorGreen, len(result.Merged), colorReset))
			}
			if len(result.Removed) > 0 {
				parts = append(parts, fmt.Sprintf("%s%d removed%s", colorYellow, len(result.Removed), colorReset))
			}
			if len(result.KeptLocal) > 0 {
				parts = append(parts, fmt.Sprintf("%s%d kept%s", colorYellow, len(result.KeptLocal), colorReset))
			}
			if len(result.Conflicts) > 0 {
				parts = append(parts, fmt.Sprintf("%s%d conflicts%s", colorYellow, len(result.Conflicts), colorReset))
			}
			if len(result.Errors) > 0 {
				parts = append(parts, fmt.Sprintf("%s%d failed%s", colorYellow, len(result.Errors), colorReset))
			}
			if len(parts) > 0 {
				fmt.Printf("%s✓%s Pull complete: %s\n", colorGreen, colorReset, strings.Join(parts, ", "))
			}

			if len(result.Conflicts) > 0 {
				fmt.Printf("\n%sConflicts (both local and remote changed):%s\n", colorYellow, colorReset)
				for _, c := range result.Conflicts {
					fmt.Printf("  %s•%s %s\n", colorYellow, colorReset, c)
				}
				fmt.Printf("\n%sLocal versions kept. Remote saved as .conflict files.%s\n", colorDim, colorReset)
				fmt.Printf("%sRun '%scodex-sync conflicts%s%s' to review and resolve.%s\n", colorDim, colorCyan, colorReset, colorDim, colorReset)
			}

			if len(result.Removed) > 0 {
				fmt.Printf("\n%sRemoved (vanished from remote; moved to %s):%s\n", colorDim, config.TrashDirPath(), colorReset)
				for _, p := range result.Removed {
					fmt.Printf("  %s-%s %s\n", colorYellow, colorReset, p)
				}
			}
			if len(result.KeptLocal) > 0 {
				fmt.Printf("\n%sKept (vanished from remote but changed locally):%s\n", colorDim, colorReset)
				for _, p := range result.KeptLocal {
					fmt.Printf("  %s•%s %s\n", colorYellow, colorReset, p)
				}
			}
		}
	}

	return reportSyncErrors(cmd, os.Stderr, result.Errors)
}

func changelogCmd() *cobra.Command {
	var limit int

	cmd := &cobra.Command{
		Use:   "changelog",
		Short: "Show release history and changelog",
		Long: `Display the release history of codex-sync with version notes.

Examples:
  codex-sync changelog          # Show recent releases
  codex-sync changelog --limit 5 # Show last 5 releases`,
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Printf("%s⋯%s Fetching releases...\n\n", colorDim, colorReset)

			releases, err := getAllReleases(limit)
			if err != nil {
				if errors.Is(err, errNoReleases) {
					fmt.Printf("%sNo published releases yet.%s Update from source:\n  git pull && make build && make install\n", colorYellow, colorReset)
					return nil
				}
				return fmt.Errorf("failed to fetch changelog: %w", err)
			}

			if len(releases) == 0 {
				fmt.Printf("%sNo releases found.%s\n", colorDim, colorReset)
				return nil
			}

			// Header
			fmt.Printf("%s╭─────────────────────────────────────────────────────────────╮%s\n", colorCyan, colorReset)
			fmt.Printf("%s│%s  %sCODEX-SYNC CHANGELOG%s                                       %s│%s\n", colorCyan, colorReset, colorBold, colorReset, colorCyan, colorReset)
			fmt.Printf("%s╰─────────────────────────────────────────────────────────────╯%s\n\n", colorCyan, colorReset)

			currentVersion := strings.TrimPrefix(version, "v")

			for i, release := range releases {
				tagVersion := strings.TrimPrefix(release.TagName, "v")
				isCurrent := tagVersion == currentVersion

				// Version header with current marker
				if isCurrent {
					fmt.Printf("%s▸ %s%s %s(current)%s\n", colorGreen, release.TagName, colorReset, colorGreen, colorReset)
				} else {
					fmt.Printf("%s▸ %s%s\n", colorCyan, release.TagName, colorReset)
				}

				// Release date
				if release.PublishedAt != "" {
					if t, err := time.Parse(time.RFC3339, release.PublishedAt); err == nil {
						fmt.Printf("  %sReleased: %s%s\n", colorDim, t.Format("January 2, 2006"), colorReset)
					}
				}

				// Release notes (body)
				if release.Body != "" {
					fmt.Println()
					printReleaseBody(release.Body)
				}

				// Separator between releases
				if i < len(releases)-1 {
					fmt.Printf("\n%s───────────────────────────────────────────────────────────────%s\n\n", colorDim, colorReset)
				}
			}

			fmt.Println()
			fmt.Printf("%sView all releases: %shttps://github.com/d-jiao/codex-sync/releases%s\n", colorDim, colorCyan, colorReset)
			fmt.Println()

			return nil
		},
	}

	cmd.Flags().IntVarP(&limit, "limit", "n", 10, "Number of releases to show")

	return cmd
}

// GitHubReleaseWithBody extends GitHubRelease with body and published date
type GitHubReleaseWithBody struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func getAllReleases(limit int) ([]GitHubReleaseWithBody, error) {
	url := releasesURL(limit)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	req.Header.Set("User-Agent", "codex-sync/"+version)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, errNoReleases
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned status %d", resp.StatusCode)
	}

	var releases []GitHubReleaseWithBody
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return nil, err
	}

	return releases, nil
}

func printReleaseBody(body string) {
	lines := strings.Split(body, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		// Format markdown-style headers
		if strings.HasPrefix(line, "## ") {
			fmt.Printf("  %s%s%s\n", colorBold, strings.TrimPrefix(line, "## "), colorReset)
			continue
		}
		if strings.HasPrefix(line, "### ") {
			fmt.Printf("  %s%s%s\n", colorBold, strings.TrimPrefix(line, "### "), colorReset)
			continue
		}

		// Format bullet points
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			content := strings.TrimPrefix(strings.TrimPrefix(line, "- "), "* ")
			fmt.Printf("  %s•%s %s\n", colorCyan, colorReset, content)
			continue
		}

		// Regular text
		fmt.Printf("  %s\n", line)
	}
}

// pathsCmd manages sync paths and exclude filters
func pathsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "paths",
		Short: "Manage sync paths and exclude filters",
		Long: `Control which paths under ~/.codex/ are synced.

Effective sync = sync_list − exclude_list

Use 'paths add' to include a path, 'paths remove' to exclude it.
Use 'paths exclude' for sub-path glob filters (e.g., skip node_modules inside skills/).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPathsList()
		},
	}
	cmd.AddCommand(
		pathsListCmd(),
		pathsAddCmd(),
		pathsRemoveCmd(),
		pathsExcludeCmd(),
		pathsUnexcludeCmd(),
		pathsResetCmd(),
	)
	return cmd
}

func pathsListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "Show sync paths and exclude filters",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPathsList()
		},
	}
}

func runPathsList() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	mgr := paths.NewManager(cfg.SyncPaths, cfg.Exclude, config.BaseDir(), cfg.Scope)
	status := mgr.Status()

	source := "default"
	if status.IsCustomized {
		source = "config.yaml"
	}

	scopeLabel := cfg.Scope
	if scopeLabel == "" {
		scopeLabel = config.ScopeFull
	}

	// List what actually syncs, not the raw config list. Under sessions scope
	// the effective set is the intersection with SessionSyncPaths, so showing
	// cfg.SyncPaths verbatim would advertise paths that are never uploaded.
	effective := make(map[string]struct{})
	for _, p := range cfg.GetEffectiveSyncPaths() {
		effective[p] = struct{}{}
	}

	var outOfScope []string

	fmt.Printf("\n%sSync Paths%s (%s, scope: %s):\n", colorBold, colorReset, source, scopeLabel)
	for _, p := range status.SyncPaths {
		if _, ok := effective[p]; !ok {
			outOfScope = append(outOfScope, p)
			continue
		}
		marker := colorGreen + "+" + colorReset
		if !mgr.IsDefault(p) {
			marker = colorCyan + "+" + colorReset + " (custom)"
		}
		fmt.Printf("  %s %s\n", marker, p)
	}

	if len(outOfScope) > 0 {
		fmt.Printf("\n%sNot synced%s (outside the %q scope):\n", colorBold, colorReset, scopeLabel)
		for _, p := range outOfScope {
			fmt.Printf("  %s-%s %s\n", colorYellow, colorReset, p)
		}
		fmt.Printf("\n  These remain in config.yaml and apply again if scope is set to %q.\n",
			config.ScopeFull)
	}

	if len(status.Excludes) > 0 {
		fmt.Printf("\n%sExclude Filters%s:\n", colorBold, colorReset)
		for _, e := range status.Excludes {
			fmt.Printf("  %s-%s %s\n", colorYellow, colorReset, e)
		}
	}

	fmt.Println()
	return nil
}

func pathsAddCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add <path>",
		Short: "Add a path to sync",
		Long: `Add a relative path under ~/.codex/ to the sync list.

If the path was previously removed (and has an exclude), the
conflicting exclude is automatically removed.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}

			mgr := paths.NewManager(cfg.SyncPaths, cfg.Exclude, config.BaseDir(), cfg.Scope)
			result := mgr.Add(args[0])

			if result.Invalid != nil {
				return fmt.Errorf("invalid sync path: %w", result.Invalid)
			}

			if result.OutOfScope {
				fmt.Printf("%s!%s %s is outside the %q scope and would not be synced\n",
					colorYellow, colorReset, args[0], config.ScopeSessions)
				fmt.Printf("  Set %sscope: full%s in %s to sync paths beyond session data.\n",
					colorCyan, colorReset, config.ConfigFilePath())
				return nil
			}

			if result.AlreadyExists {
				fmt.Printf("%s!%s %s is already in the sync list\n", colorYellow, colorReset, args[0])
				return nil
			}

			if result.PathMissing {
				fmt.Printf("%s!%s %s does not exist under ~/.codex (adding anyway)\n", colorYellow, colorReset, args[0])
			}

			cfg.SyncPaths = mgr.SyncPaths()
			cfg.Exclude = mgr.Excludes()
			if err := config.Save(cfg); err != nil {
				return err
			}

			fmt.Printf("%s✓%s Added %s to sync\n", colorGreen, colorReset, args[0])
			if result.ExcludesRemoved > 0 {
				fmt.Printf("%s✓%s Removed %d conflicting exclude(s)\n", colorGreen, colorReset, result.ExcludesRemoved)
			}
			return nil
		},
	}
}

func pathsRemoveCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "remove <path>",
		Short: "Remove a path from sync",
		Long: `Remove a path from the sync list.

Default paths are also added to excludes so they stay off after reset.
Custom paths are simply removed from the list.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}

			mgr := paths.NewManager(cfg.SyncPaths, cfg.Exclude, config.BaseDir(), cfg.Scope)

			if !mgr.HasPath(args[0]) {
				fmt.Printf("%s!%s %s is not in the sync list\n", colorYellow, colorReset, args[0])
				return nil
			}

			if !force {
				var confirm bool
				prompt := &survey.Confirm{
					Message: fmt.Sprintf("Remove %q from sync?", args[0]),
					Default: false,
				}
				if err := survey.AskOne(prompt, &confirm); err != nil || !confirm {
					fmt.Println("  Cancelled.")
					return nil
				}
			}

			result := mgr.Remove(args[0])
			cfg.SyncPaths = mgr.SyncPaths()
			cfg.Exclude = mgr.Excludes()
			if err := config.Save(cfg); err != nil {
				return err
			}

			fmt.Printf("%s✓%s Removed %s from sync\n", colorGreen, colorReset, args[0])
			if result.ExcludeAdded != "" {
				fmt.Printf("%s✓%s Added exclude %s (survives reset)\n", colorGreen, colorReset, result.ExcludeAdded)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Skip confirmation")
	return cmd
}

func pathsExcludeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "exclude <glob>",
		Short: "Add a sub-path glob filter",
		Long: `Add a glob pattern to skip files inside a synced directory.

Use for filtering within a sync path (e.g., skip node_modules).
To stop syncing a whole path, use 'paths remove' instead.

Glob syntax: dir/*, dir/**, **/*.ext`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}

			mgr := paths.NewManager(cfg.SyncPaths, cfg.Exclude, config.BaseDir(), cfg.Scope)
			result := mgr.AddExclude(args[0])

			if result.IsSyncPath {
				fmt.Printf("%s!%s %q is a sync path — use 'paths remove %s' instead\n",
					colorYellow, colorReset, args[0], args[0])
				return nil
			}

			if result.AlreadyExists {
				fmt.Printf("%s!%s %s is already in the exclude list\n", colorYellow, colorReset, args[0])
				return nil
			}

			cfg.Exclude = mgr.Excludes()
			if err := config.Save(cfg); err != nil {
				return err
			}

			fmt.Printf("%s✓%s Added exclude filter: %s\n", colorGreen, colorReset, args[0])
			return nil
		},
	}
}

func pathsUnexcludeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unexclude <glob>",
		Short: "Remove a sub-path glob filter",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}

			mgr := paths.NewManager(cfg.SyncPaths, cfg.Exclude, config.BaseDir(), cfg.Scope)
			result := mgr.RemoveExclude(args[0])

			if result.NotFound {
				fmt.Printf("%s!%s %s not found in exclude list\n", colorYellow, colorReset, args[0])
				return nil
			}

			cfg.Exclude = mgr.Excludes()
			if err := config.Save(cfg); err != nil {
				return err
			}

			fmt.Printf("%s✓%s Removed exclude filter: %s\n", colorGreen, colorReset, args[0])
			return nil
		},
	}
}

func pathsResetCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "reset",
		Short: "Restore default sync paths and clear excludes",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !force {
				var confirm bool
				prompt := &survey.Confirm{
					Message: "Reset all sync paths and filters to defaults?",
					Default: false,
				}
				if err := survey.AskOne(prompt, &confirm); err != nil || !confirm {
					fmt.Println("  Cancelled.")
					return nil
				}
			}

			cfg, err := config.Load()
			if err != nil {
				return err
			}

			cfg.SyncPaths = nil
			cfg.Exclude = nil
			if err := config.Save(cfg); err != nil {
				return err
			}

			fmt.Printf("%s✓%s Sync paths reset to defaults\n", colorGreen, colorReset)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Skip confirmation")
	return cmd
}
