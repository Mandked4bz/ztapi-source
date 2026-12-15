//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

func run() error {
	mode := flag.String("mode", "", "schema or apply")
	operator := flag.Int("operator", 0, "enabled root operator ID for apply")
	digest := flag.String("csv-sha256", "", "SHA-256 of the protected local CSV")
	flag.Parse()
	if flag.NArg() != 0 || os.Getenv("SQL_DSN") == "" ||
		(*mode != "schema" && (*mode != "apply" || *operator < 1 || len(*digest) != 64)) {
		return errors.New("expected SQL_DSN and a valid explicit mode")
	}
	if err := os.Setenv("ZTAPI_SKIP_STARTUP_DB_MIGRATIONS", "true"); err != nil {
		return err
	}
	if *mode == "apply" && os.Getenv("ZTAPI_CLIENT_TRIAL_ENABLED") != "true" {
		return errors.New("account policy enforcement must be enabled before provisioning")
	}
	if err := model.InitDB(); err != nil {
		return errors.New("trial command database initialization failed")
	}
	db, err := model.DB.DB()
	if err != nil {
		return errors.New("trial command database handle unavailable")
	}
	defer db.Close()
	if *mode == "schema" {
		if err := model.MigrateZTAPIClientTrials(model.DB); err != nil {
			return errors.New("trial schema migration failed")
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]bool{"trial_schema_ready": true})
	}
	const bound = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, bound+1))
	var accounts []model.ZTAPIClientTrialSeedAccount
	if err != nil || len(raw) > bound || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil ||
		common.DecodeJsonStrict(bytes.NewReader(raw), &accounts) != nil {
		return errors.New("invalid hashed batch input")
	}
	receipt, err := model.SeedZTAPIClientTrialBatch(*operator, *digest, accounts)
	if err != nil {
		return errors.New("batch did not apply; check permissions, schema and replay identity")
	}
	return json.NewEncoder(os.Stdout).Encode(receipt)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
