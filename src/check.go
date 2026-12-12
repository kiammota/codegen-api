package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

func runCheck(args []string) (string, error) {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	templatesFlag := fs.String("templates", "", "override CODEGEN_TEMPLATES_DIR")
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() > 0 {
		return "", fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	var b strings.Builder
	var errs []string

	cfgPath, err := resolveConfigPath()
	if err != nil {
		errs = append(errs, fmt.Sprintf("config: %v", err))
	} else {
		cfg, exists, err := loadConfigReadOnly(cfgPath)
		if err != nil {
			errs = append(errs, fmt.Sprintf("config: %v", err))
		} else if exists {
			fmt.Fprintf(&b, "config: ok (%s, cooldown=%ds, max_per_recipient_per_hour=%d)\n",
				cfgPath, cfg.Limits.SendCooldownSeconds, cfg.Limits.SendMaxPerRecipientPerHour)
		} else {
			fmt.Fprintf(&b, "config: defaults used (%s not found; not created)\n", cfgPath)
		}
	}

	templatesDir := strings.TrimSpace(*templatesFlag)
	if templatesDir == "" {
		templatesDir = strings.TrimSpace(os.Getenv("CODEGEN_TEMPLATES_DIR"))
	}
	if templatesDir == "" {
		b.WriteString("templates: unset (0 services, 0 templates, 0 locales)\n")
	} else {
		catalog, err := loadTemplatesDir(templatesDir)
		if err != nil {
			errs = append(errs, fmt.Sprintf("templates: %v", err))
		} else {
			st := catalog.stats()
			fmt.Fprintf(&b, "templates: ok (%s: %d services, %d templates, %d locales)\n",
				templatesDir, st.Services, st.Templates, st.Locales)
		}
	}

	smtpCfg, err := loadSMTPConfigFromEnv()
	if err != nil {
		errs = append(errs, fmt.Sprintf("smtp: %v", err))
	} else if smtpCfg == nil {
		b.WriteString("smtp: disabled (CODEGEN_SMTP_HOST unset)\n")
	} else {
		fmt.Fprintf(&b, "smtp: ok (host=%s port=%d security=%s timeout=%s from=%s)\n",
			smtpCfg.Host, smtpCfg.Port, smtpCfg.Security, smtpCfg.Timeout, smtpCfg.FromAddress)
	}

	if len(errs) > 0 {
		for _, e := range errs {
			fmt.Fprintf(&b, "error: %s\n", e)
		}
		return b.String(), fmt.Errorf("check failed: %s", strings.Join(errs, "; "))
	}

	return b.String(), nil
}
