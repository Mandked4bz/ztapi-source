package model

import (
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const approvedTrialRegrant = "be6ed98ccbdf854852483273e66074ce67caf35192b72a6bd22257d2cd9f1add"

// Fixed scope: operator, original batch digest, and approval digest. No
// caller-provided owner list, grant amount, or alternate seat count.
func trialRegrantCLIPlan(args []string) (trialRegrantPlan, error) {
	if len(args) != 3 || args[2] != approvedTrialRegrant {
		return trialRegrantPlan{}, errZTAPIClientTrialInvalidBatch
	}
	operator, err := strconv.Atoi(args[0])
	if err != nil || strconv.Itoa(operator) != args[0] {
		return trialRegrantPlan{}, errZTAPIClientTrialInvalidBatch
	}
	p := trialRegrantPlan{
		OperatorID: operator, BatchSHA256: args[1], ApprovalSHA256: args[2],
		Seats: 10, CapQuota: 510_000_000,
	}
	for i := range p.OwnerBySlot {
		p.OwnerBySlot[i] = 304 + i
	}
	return p, p.validate()
}

// RunTrialRegrantCLI runs before server initialization in an explicit one-shot
// process. The transaction checks the active root operator under lock.
func RunTrialRegrantCLI(args []string, out io.Writer) error {
	p, err := trialRegrantCLIPlan(args)
	if err != nil {
		return err
	}
	if os.Getenv("NODE_TYPE") != "slave" || !strings.Contains(os.Getenv("SQL_DSN"), "@tcp(") {
		return errZTAPIClientTrialInvalidBatch
	}
	if err := os.Setenv("ZTAPI_SKIP_STARTUP_DB_MIGRATIONS", "true"); err != nil {
		return err
	}
	if err := InitDB(); err != nil {
		return err
	}
	db, err := DB.DB()
	if err != nil {
		return err
	}
	defer db.Close()
	if !common.UsingMySQL {
		return errZTAPIClientTrialInvalidBatch
	}
	receipt, err := regrantZTAPIClientTrialBatch(p)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(receipt)
}
