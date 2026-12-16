package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/brf-tech/filex/backend/internal/doctor"
	"github.com/brf-tech/filex/backend/internal/server"
)

func doctorCmd() *cobra.Command {
	var offline, asJSON bool
	var failOn, lang string
	cmd := &cobra.Command{Use: "doctor", Short: "Check this installation, including a temporary write to each writable storage", Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if failOn != "warning" && failOn != "error" {
				return &exitError{2, errors.New("--fail-on must be warning or error")}
			}
			cfg, err := loadConfig()
			var report doctor.Report
			if err != nil {
				report = doctor.Failure(lang, "config_error")
			} else {
				report = server.Doctor(cmd.Context(), cfg, lang, offline)
			}
			return printDoctor(cmd.OutOrStdout(), report, asJSON, failOn)
		}}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write a single JSON report")
	cmd.Flags().BoolVar(&offline, "offline", false, "Skip the update feed (remote storages are still probed)")
	cmd.Flags().StringVar(&failOn, "fail-on", "error", "Exit nonzero on warning or error")
	cmd.Flags().StringVar(&lang, "lang", os.Getenv("FILEX_LANG"), "Report language (en or tr)")
	return cmd
}

func printDoctor(out io.Writer, r doctor.Report, asJSON bool, failOn string) error {
	var err error
	if asJSON {
		err = json.NewEncoder(out).Encode(r)
	} else {
		_, err = fmt.Fprintf(out, "filex %s [%s]\n", r.Version, r.Level)
		for _, c := range r.Checks {
			if err != nil {
				break
			}
			subject := ""
			switch {
			case c.Name != "":
				subject = " (" + c.Name + ", id " + c.Subject + ")"
			case c.Subject != "":
				subject = " (" + c.Subject + ")"
			}
			_, err = fmt.Fprintf(out, "[%s] %s%s: %s\n", c.Level, c.Code, subject, c.Message)
		}
	}
	if err != nil {
		return &exitError{2, err}
	}
	code := 0
	if r.Level == doctor.Error {
		code = 2
	} else if r.Level == doctor.Warning && failOn == "warning" {
		code = 1
	}
	if code != 0 {
		return &reportedError{err: &exitError{code, errors.New(string(r.Level))}}
	}
	return nil
}
