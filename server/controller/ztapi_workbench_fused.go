package controller

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const WorkbenchFusedCapability = "single-v1"
const WorkbenchFusedHeader = "X-ZTAPI-Workbench-Fused"
const workbenchFusedTokenKey = "ztapi-workbench-fused-token"
const WorkbenchFusedControlFenceKey = "ztapi-workbench-fused-control-fence"

func WorkbenchFusedEnabled() bool { return os.Getenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD") == "true" }

func fusedSingleHeader(c *gin.Context, name string, required bool) (string, bool) {
	v := c.Request.Header.Values(name)
	if len(v) == 0 && !required {
		return "", true
	}
	return c.GetHeader(name), len(v) == 1 && v[0] != ""
}

// The original body remains in the request's bounded body storage. Reserve and
// relay preflight independently validate that same body and frozen quote.
func ReserveZTAPIWorkbenchFused(c *gin.Context, key *model.Token, limit int64, messages bool) *model.ZTAPIRequestSettlement {
	version, versionOK := fusedSingleHeader(c, WorkbenchFusedHeader, true)
	task, taskOK := fusedSingleHeader(c, "X-ZTAPI-Task", true)
	attempt, attemptOK := fusedSingleHeader(c, "X-ZTAPI-Workbench-Attempt", true)
	hold, holdOK := fusedSingleHeader(c, "X-ZTAPI-Hold", true)
	step, stepOK := fusedSingleHeader(c, "X-ZTAPI-Workbench-Step", true)
	proof, proofOK := fusedSingleHeader(c, "X-ZTAPI-Workbench-Proof", true)
	stage, stageOK := fusedSingleHeader(c, "X-ZTAPI-Workbench-Stage", true)
	parent, parentOK := fusedSingleHeader(c, "X-ZTAPI-Workbench-Parent", false)
	parentLimit, parentLimitOK := fusedSingleHeader(c, "X-ZTAPI-Workbench-Parent-Limit", false)
	retryOf, retryOK := fusedSingleHeader(c, "X-ZTAPI-Workbench-Retry-Of", false)
	retryLimit, retryLimitOK := fusedSingleHeader(c, "X-ZTAPI-Workbench-Retry-Cap", false)
	resume, resumeOK := fusedSingleHeader(c, workbenchStreamHeader, true)
	if !versionOK || version != WorkbenchFusedCapability || !taskOK || !attemptOK || !holdOK || !stepOK || !proofOK ||
		!stageOK || !parentOK || !parentLimitOK || !retryOK || !retryLimitOK || !resumeOK || resume != workbenchResumableStreamProtocol ||
		!workbenchReplayUUID.MatchString(task) || !workbenchReplayUUID.MatchString(attempt) ||
		!workbenchReplayUUID.MatchString(step) || !validWorkbenchFusedProof(proof) ||
		(stage != "main" && stage != "child") || (parent == "") != (parentLimit == "") || (retryOf == "") != (retryLimit == "") ||
		c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery || c.GetHeader("Content-Type") != "application/json" ||
		(messages && c.GetHeader("anthropic-beta") != "") {
		c.Status(http.StatusBadRequest)
		return nil
	}
	boundHold := uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", key.UserId, task, attempt))).String()
	if hold != boundHold {
		c.Status(http.StatusBadRequest)
		return nil
	}
	var parentCap, retryCap int64
	var err error
	if parentLimit != "" {
		parentCap, err = strconv.ParseInt(parentLimit, 10, 64)
		if err != nil || parentCap < 1 {
			c.Status(http.StatusBadRequest)
			return nil
		}
	}
	if retryLimit != "" {
		retryCap, err = strconv.ParseInt(retryLimit, 10, 64)
		if err != nil || retryCap < 1 || retryCap > model.ZTAPIWorkbenchMaxRetryCap {
			c.Status(http.StatusBadRequest)
			return nil
		}
	}
	execution, _ := model.ZTAPIWorkbenchExecutionFromContext(c.Request.Context())
	maxWire := int64(model.ZTAPIWorkbenchMaxWire)
	if execution.UsesInlineImages() || common.ZTAPIRC70TextOnlyPublic(key.ModelLimits) {
		maxWire = model.ZTAPIWorkbenchMaxImageWire
	}
	if c.Request.ContentLength > maxWire {
		c.Status(http.StatusRequestEntityTooLarge)
		return nil
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxWire)
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage.Size() > maxWire {
		c.Status(http.StatusRequestEntityTooLarge)
		return nil
	}
	wire, err := storage.Bytes()
	if err != nil || len(wire) == 0 {
		c.Status(http.StatusBadRequest)
		return nil
	}
	c.Header(WorkbenchFusedHeader, WorkbenchFusedCapability)
	rows := admitWorkbenchReserve(c, key, limit, messages, workbenchReserveRequest{
		Task: task, Request: attempt, Model: key.ModelLimits, ParentTask: parent, ParentLimit: parentCap,
		Legs: []workbenchReserveLeg{{Stage: stage, Wire: string(wire)}},
	}, len(wire), &model.ZTAPIWorkbenchFusedAttempt{Hold: hold, TaskID: task, StepID: step,
		ResumeHash: common.HashZTAPIKey(proof), RetryOf: retryOf, RetryCap: retryCap})
	if len(rows) != 1 {
		return nil
	}
	row := &rows[0]
	// Set on the outer writer before relay buffering, heartbeat or early exits.
	if row.ReservedQuota > 0 {
		c.Header("X-ZTAPI-Workbench-Reserved-Quota", strconv.FormatInt(row.ReservedQuota, 10))
	}
	if row.Dispatched || row.Status != model.ZTAPISettlementReserved {
		c.Header("X-ZTAPI-Budget-Hold", hold)
		c.Status(http.StatusConflict)
		return nil
	}
	c.Set(workbenchFusedTokenKey, proof)
	for _, header := range []string{WorkbenchFusedHeader, "X-ZTAPI-Workbench-Attempt", "X-ZTAPI-Workbench-Step",
		"X-ZTAPI-Workbench-Proof", "X-ZTAPI-Workbench-Stage", "X-ZTAPI-Workbench-Parent", "X-ZTAPI-Workbench-Parent-Limit",
		"X-ZTAPI-Workbench-Retry-Of", "X-ZTAPI-Workbench-Retry-Cap"} {
		c.Request.Header.Del(header)
	}
	return row
}

func validWorkbenchFusedProof(proof string) bool {
	if len(proof) != 64 {
		return false
	}
	for _, ch := range proof {
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f') {
			return false
		}
	}
	return true
}

func CleanupUnclaimedWorkbenchFused(row *model.ZTAPIRequestSettlement) {
	if row == nil {
		return
	}
	// The settlement transaction arbitrates release against a concurrent claim.
	// Never clean up a dispatched or pending row in this path.
	_, _ = model.ReleaseZTAPIWorkbenchBeforeAttempt(row.OperationID, row.WorkbenchTaskID, row.UserID, row.TokenID, row.WorkbenchBodySHA256)
}

func workbenchFusedProofMatches(c *gin.Context, row *model.ZTAPIRequestSettlement, proof string) bool {
	if !validWorkbenchFusedProof(proof) {
		return false
	}
	a, err := model.GetZTAPIWorkbenchFusedAttempt(c.Request.Context(), row.OperationID)
	return err == nil && a.TaskID == row.WorkbenchTaskID &&
		subtle.ConstantTimeCompare([]byte(a.ResumeHash), []byte(common.HashZTAPIKey(proof))) == 1
}

func markWorkbenchFusedFault(c *gin.Context, task, hold string, messages bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
	defer cancel()
	row, err := loadOwnedWorkbenchSettlement(ctx, c.GetInt("id"), c.GetInt("token_id"), task, hold, messages)
	if err == nil {
		_ = model.MarkZTAPIWorkbenchFusedFault(ctx, *row)
	}
}
