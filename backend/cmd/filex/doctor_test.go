package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/doctor"
)

func TestDoctorExit(t *testing.T) {
	for _, tc := range []struct {
		level doctor.Level
		fail  string
		code  int
	}{{doctor.OK, "warning", 0}, {doctor.Warning, "error", 0}, {doctor.Warning, "warning", 1}, {doctor.Error, "error", 2}, {doctor.Error, "warning", 2}} {
		var b bytes.Buffer
		err := printDoctor(&b, doctor.Report{Level: tc.level}, true, tc.fail)
		require.Equal(t, tc.code, exitCode(err))
		require.True(t, json.Valid(b.Bytes()))
		if tc.code != 0 {
			require.True(t, alreadyReported(err))
		}
	}
}

func TestDoctorBadConfig(t *testing.T) {
	old := configPath
	defer func() { configPath = old }()
	configPath = filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte("db: [sensitive-placeholder"), 0600))
	cmd := doctorCmd()
	cmd.SetArgs([]string{"--json", "--offline"})
	var b bytes.Buffer
	cmd.SetOut(&b)
	cmd.SetErr(&b)
	require.Equal(t, 2, exitCode(cmd.Execute()))
	require.True(t, json.Valid(b.Bytes()))
	require.Contains(t, b.String(), "doctor.config_error")
	require.NotContains(t, b.String(), "sensitive-placeholder")
}

func TestDoctorTextNamesStorages(t *testing.T) {
	var b bytes.Buffer
	r := doctor.Report{Level: doctor.Warning, Version: "1.0.0", Checks: []doctor.Check{
		{Code: "doctor.storage_skipped", Level: doctor.Warning, Subject: "3", Name: "Team files", Message: "Not checked"},
		{Code: "doctor.settings_drift", Level: doctor.Warning, Subject: "cache.max_gb", Message: "Saved setting wins"},
	}}
	require.NoError(t, printDoctor(&b, r, false, "error"))
	require.Contains(t, b.String(), "doctor.storage_skipped (Team files, id 3): Not checked")
	require.Contains(t, b.String(), "doctor.settings_drift (cache.max_gb): Saved setting wins")
}
