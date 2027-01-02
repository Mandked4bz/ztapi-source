package router

import (
	"bytes"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const workbenchAcceptanceKeyLimit = model.MaxBalanceLedgerQuota

var workbenchAcceptanceKeyName = regexp.MustCompile(`^workbench-r37-[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)
var workbenchAcceptanceModelName = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
var workbenchDispatchID = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)

type WorkbenchAcceptanceConfig struct {
	TaskLimitQuota int64                      `json:"task_limit_quota"`
	UserIDs        []int                      `json:"user_ids"`
	Models         []WorkbenchAcceptanceModel `json:"models"`
	Locked         bool                       `json:"locked"`
	LoginOnly      bool                       `json:"login_only"`
}

type WorkbenchAcceptanceModel struct {
	Model            string                         `json:"model"`
	Version          uint64                         `json:"version"`
	SnapshotID       int64                          `json:"snapshot_id"`
	ChannelID        int                            `json:"channel_id"`
	UpstreamOrigin   string                         `json:"upstream_origin,omitempty"`
	CredentialSHA256 string                         `json:"credential_sha256,omitempty"`
	Execution        *model.ZTAPIWorkbenchExecution `json:"execution,omitempty"`
}

type workbenchAcceptancePolicy struct {
	users                map[int]bool
	allActiveUsers       bool
	models               map[string]WorkbenchAcceptanceModel
	messagesChannelType  int
	jointExecution       bool
	generationControls   bool
	fusedLimit           int64
	jointCaps            map[string]model.ZTAPIWorkbenchPilotPolicy
	rc39VisionMetering   bool
	rc39QAGroup          string
	rc40VisionQAUsername string
	qianxing             *workbenchQianxingTransition
	promptCacheQA        *workbenchPromptCacheQA
}

func newWorkbenchAcceptancePolicy(config WorkbenchAcceptanceConfig) (workbenchAcceptancePolicy, error) {
	return newWorkbenchAccountPolicy(config, false)
}

func newWorkbenchAccountPolicy(config WorkbenchAcceptanceConfig, allActiveUsers bool) (workbenchAcceptancePolicy, error) {
	return newWorkbenchPolicy(config, allActiveUsers, false)
}

func newWorkbenchPolicy(config WorkbenchAcceptanceConfig, allActiveUsers, jointExecution bool) (workbenchAcceptancePolicy, error) {
	return newWorkbenchPolicyWithCaps(config, allActiveUsers, jointExecution, nil)
}

func newWorkbenchPolicyWithCaps(config WorkbenchAcceptanceConfig, allActiveUsers, jointExecution bool, rc39 map[string]model.ZTAPIWorkbenchPilotPolicy) (workbenchAcceptancePolicy, error) {
	p := workbenchAcceptancePolicy{users: make(map[int]bool), allActiveUsers: allActiveUsers,
		models: make(map[string]WorkbenchAcceptanceModel), jointExecution: jointExecution, jointCaps: rc39, rc39VisionMetering: len(rc39) != 0}
	hasAllowlist := len(config.UserIDs) > 0
	invalidAccounts := len(config.UserIDs) > 20 || allActiveUsers == hasAllowlist
	if config.TaskLimitQuota < 1 || config.TaskLimitQuota > workbenchAcceptanceKeyLimit ||
		invalidAccounts || (!config.LoginOnly && !jointExecution && len(config.Models) < 1) ||
		len(config.Models) > 64 || (config.LoginOnly && (!config.Locked || len(config.Models) != 0)) {
		return p, errors.New("invalid workbench acceptance bounds")
	}
	for _, id := range config.UserIDs {
		if id < 1 || p.users[id] {
			return p, errors.New("invalid workbench acceptance account")
		}
		p.users[id] = true
	}
	for _, item := range config.Models {
		if !workbenchAcceptanceModelName.MatchString(item.Model) || item.Version < 1 || item.SnapshotID < 1 ||
			item.ChannelID < 1 || p.models[item.Model].Model != "" ||
			(jointExecution && !p.rc39VisionMetering && !validJointWorkbenchPin(item)) || (!jointExecution && item.Execution != nil) {
			return p, errors.New("invalid workbench acceptance publication")
		}
		if p.rc39VisionMetering {
			cap := rc39[item.Model]
			if item.Execution == nil {
				return p, errors.New("missing RC39 vision execution pin")
			}
			e := *item.Execution
			e.PinnedChannelID = item.ChannelID
			bound, _, ok := cap.BindRC39VisionExecution(e, time.Now())
			if !ok {
				return p, errors.New("invalid RC39 vision execution pin")
			}
			item.Execution = &bound
			p.rc39QAGroup = cap.QAGroup
			p.rc40VisionQAUsername = cap.RC40VisionQAUsername()
		}
		if !p.rc39VisionMetering && item.Execution != nil && (item.UpstreamOrigin == "https://fast.qianxing.pro" || common.ZTAPIRC70TextOnlyPublic(item.Model)) {
			bound := bindWorkbenchUpstream(item)
			item.Execution = &bound
		}
		p.models[item.Model] = item
	}
	return p, nil
}

func (p workbenchAcceptancePolicy) allowedAccount(id int) (*model.User, bool) {
	if id < 1 || (!p.allActiveUsers && !p.users[id]) {
		return nil, false
	}
	user, err := model.GetUserById(id, false)
	return user, err == nil && user.Status == common.UserStatusEnabled && user.Role == common.RoleCommonUser &&
		(!p.rc39VisionMetering || user.Group == p.rc39QAGroup) &&
		(p.rc40VisionQAUsername == "" || user.Username == p.rc40VisionQAUsername)
}

func (p workbenchAcceptancePolicy) usableModel(c *gin.Context, id, group string) bool {
	return p.usableModelWithRuntime(c, id, group, nil)
}

func (p workbenchAcceptancePolicy) usableModelWithRuntime(c *gin.Context, id, group string, preloaded map[string]model.ZTAPIRuntimePublication) bool {
	return p.usableModelSnapshot(c, id, group, preloaded) != nil
}

func (p workbenchAcceptancePolicy) usableModelSnapshot(c *gin.Context, id, group string, preloaded map[string]model.ZTAPIRuntimePublication) *relaycommon.ZTAPIPublicationSnapshot {
	var snapshot *relaycommon.ZTAPIPublicationSnapshot
	if err := p.withCatalogRead(c, func() error {
		snapshot = p.readUsableModelSnapshot(c, id, group, preloaded)
		return nil
	}); err != nil {
		return nil
	}
	return snapshot
}

func (p workbenchAcceptancePolicy) readUsableModelSnapshot(c *gin.Context, id, group string, preloaded map[string]model.ZTAPIRuntimePublication) *relaycommon.ZTAPIPublicationSnapshot {
	pin, ok := p.models[id]
	if p.qianxing != nil {
		pairs, err := p.qianxingPairs(c)
		if err != nil {
			return nil
		}
		if len(pairs) > 0 {
			if preloaded == nil {
				pub, err := model.GetZTAPIWorkbenchCurrentPublication(c.Request.Context(), id)
				if err != nil {
					return nil
				}
				preloaded = map[string]model.ZTAPIRuntimePublication{id: *pub}
			}
			pub, found := preloaded[id]
			if !found {
				return nil
			}
			pin = p.pinForQianxingRuntime(c.Request.Context(), pairs, pub)
			ok = pin.Model != ""
		}
	}
	if !ok || group == "" || group == "auto" {
		return nil
	}
	var runtime *model.ZTAPIRuntimePublication
	if p.jointExecution {
		runtime = p.jointAuthorizedPublication(c, pin, group, preloaded)
		if runtime == nil && preloaded != nil && p.followsWorkbenchPublication() && p.qianxing == nil {
			// Retry a publication that changed during the directory scan once.
			runtime = p.jointAuthorizedPublication(c, pin, group, nil)
		}
		if runtime == nil {
			return nil
		}
	}
	common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	var snapshot *relaycommon.ZTAPIPublicationSnapshot
	var err error
	if runtime != nil {
		pub := *runtime
		if p.followsWorkbenchPublication() {
			// The catalog can label visual chat as multimodal. The Workbench
			// authority still uses the token ledger, not image-generation pricing.
			pub.Modality = model.ZTAPIModalityText
		}
		middleware.PinZTAPIWorkbenchPublication(c, id, pub.Version, pub.SnapshotID, pin.ChannelID)
		snapshot, err = middleware.LoadZTAPIWorkbenchPublicationFromRuntime(c, id, pub)
		if snapshot != nil && p.followsWorkbenchPublication() {
			snapshot.WorkbenchSnapshotID = pub.SnapshotID
		}
	} else {
		middleware.PinZTAPIWorkbenchPublication(c, id, pin.Version, pin.SnapshotID, pin.ChannelID)
		snapshot, err = middleware.LoadZTAPIWorkbenchPublication(c, id)
	}
	if err != nil || snapshot.Modality != model.ZTAPIModalityText ||
		(runtime == nil && !model.IsChannelEnabledForGroupModel(group, snapshot.SourceModel, pin.ChannelID)) {
		return nil
	}
	if runtime == nil || p.messagesChannelType != 0 {
		channel, err := model.GetChannelById(pin.ChannelID, false)
		if err != nil || channel.Status != common.ChannelStatusEnabled || p.messagesChannelType != 0 && channel.Type != p.messagesChannelType {
			return nil
		}
	}
	_, err = service.ZTAPIWorkbenchQuote(snapshot, 1024, 2048)
	if err != nil || p.jointExecution && pin.Execution.UsesInlineImages() && !service.ZTAPIWorkbenchImagePricingEligible(snapshot) {
		return nil
	}
	if p.followsWorkbenchPublication() && helper.ValidateZTAPIMappedPriceRoute(snapshot, pin.ChannelID, pin.UpstreamOrigin, pin.Execution.UpstreamModel) != nil {
		return nil
	}
	if p.qianxing != nil {
		var frozen model.ZTAPIModelPublicationSnapshot
		if err := model.ZTAPIWorkbenchCatalogReadDB(c.Request.Context()).First(&frozen, snapshot.WorkbenchSnapshotID).Error; err != nil {
			return nil
		}
		c.Set(workbenchRequestPinKey, workbenchAuthorizedExecutionPin{pin: pin, frozen: frozen})
	}
	return snapshot
}

func (p workbenchAcceptancePolicy) accountGate(c *gin.Context) {
	if _, ok := p.allowedAccount(c.GetInt("id")); !ok {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	c.Next()
}

func (p workbenchAcceptancePolicy) ownedTaskKey(c *gin.Context, keyID int) (*model.Token, bool) {
	token, err := model.GetTokenByIds(keyID, c.GetInt("id"))
	return token, err == nil && token.WorkbenchOnly
}

func (p workbenchAcceptancePolicy) dispatchGate(c *gin.Context) {
	user, ok := p.allowedAccount(c.GetInt("id"))
	if !ok {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	key, ok := p.ownedTaskKey(c, c.GetInt("token_id"))
	if !ok || key.UnlimitedQuota || !key.ModelLimitsEnabled || key.CrossGroupRetry || key.Group != "" ||
		key.RemainQuota < 0 || int64(key.RemainQuota) > workbenchAcceptanceKeyLimit ||
		key.ExpiredTime <= time.Now().Unix() || key.ExpiredTime > time.Now().Add(190*time.Minute).Unix() {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	route, protocol := c.FullPath(), workbenchRouteProtocol(c.FullPath())
	drain := isWorkbenchDrainRoute(route)
	isDispatch := route == "/__workbench_budget/messages" || route == "/__workbench_budget/responses"
	fused := isDispatch && len(c.Request.Header.Values(controller.WorkbenchFusedHeader)) != 0
	if fused && p.fusedLimit <= 0 {
		c.AbortWithStatus(http.StatusNotImplemented)
		return
	}
	if p.fusedLimit > 0 && protocol != "" && protocol == p.modelProtocol(key.ModelLimits) &&
		(strings.HasSuffix(route, "/subscribe") || strings.HasSuffix(route, "/cancel")) {
		c.Set(controller.WorkbenchFusedControlFenceKey, true)
	}
	// Messages stream control validates the protocol on the owned hold, even
	// when a drain listener no longer has that model in its dispatch pins.
	if route != "/__workbench_budget/release" && p.jointExecution && !(drain && protocol == workbenchMessagesProtocol) &&
		(protocol == "" || protocol != p.modelProtocol(key.ModelLimits)) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if !drain {
		var snapshot *relaycommon.ZTAPIPublicationSnapshot
		var status int
		if err := p.withCatalogRead(c, func() error {
			if p.qianxing != nil && isDispatch && !fused {
				snapshot, status = p.authorizeTransitionHold(c, key, user.Group, protocol == workbenchMessagesProtocol)
				if status != 0 {
					return nil
				}
			}
			snapshot = p.readUsableModelSnapshot(c, key.ModelLimits, user.Group, nil)
			if snapshot != nil && p.followsWorkbenchPublication() && isDispatch && !fused {
				snapshot, status = workbenchOwnedFrozenPrice(c, key, p.requestPin(c, key.ModelLimits).pin, snapshot, protocol == workbenchMessagesProtocol)
			}
			return nil
		}); err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if snapshot == nil {
			if status == 0 {
				status = http.StatusForbidden
			}
			c.AbortWithStatus(status)
			return
		}
		if p.jointExecution {
			pin := p.requestPin(c, key.ModelLimits).pin
			execution := bindWorkbenchUpstream(pin)
			if len(p.jointCaps) != 0 {
				cap, ok := p.jointCaps[key.ModelLimits]
				if !ok || !cap.ValidAt(time.Now()) {
					c.AbortWithStatus(http.StatusForbidden)
					return
				}
				service.BindZTAPIWorkbenchPilotPolicy(c, cap)
			} else if execution.ImageProbeBodySHA256 != "" {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			if key.ModelLimits == model.ZTAPIWorkbenchOpusBetaModel && execution.UpstreamProtocol == "chat-completions" && !execution.UsesInlineImages() {
				service.BindZTAPIWorkbenchOpusBeta(c)
			}
			if p.followsWorkbenchPublication() {
				execution.PriceSourceID, execution.PriceSourceVersion = snapshot.PriceSourceID, snapshot.PriceSourceVersion
				middleware.BindZTAPIWorkbenchSnapshot(c, snapshot)
				if protocol == workbenchMessagesProtocol {
					p.bindPromptCacheCheck(c, user.Id, user.Group, snapshot.PublicName)
				}
			}
			c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(c.Request.Context(), execution))
		}
	}
	if fused {
		row := controller.ReserveZTAPIWorkbenchFused(c, key, p.fusedLimit, protocol == workbenchMessagesProtocol)
		if row == nil {
			c.Abort()
			return
		}
		defer controller.CleanupUnclaimedWorkbenchFused(row)
	}
	c.Next()
}

// The active publication grants the current route, not permission to reprice
// an existing hold. Relay preflight/adoption still verify the exact wire and
// persisted price JSON before dispatch, including all existing bounds.
func readWorkbenchOwnedPrice(c *gin.Context, key *model.Token, publicModel string, messages bool) (*model.ZTAPIRequestSettlement, *relaycommon.ZTAPIPublicationSnapshot, int) {
	tasks, holds := c.Request.Header.Values("X-ZTAPI-Task"), c.Request.Header.Values("X-ZTAPI-Hold")
	if len(tasks) != 1 || len(holds) != 1 || !workbenchDispatchID.MatchString(tasks[0]) || !workbenchDispatchID.MatchString(holds[0]) {
		return nil, nil, http.StatusBadRequest
	}
	var row model.ZTAPIRequestSettlement
	db := model.ZTAPIWorkbenchCatalogReadDB(c.Request.Context())
	ordinaryTask := db.Model(&model.ZTAPIWorkbenchTask{}).Select("id").
		Where("id = ? AND user_id = ? AND model = ? AND pilot_batch_id = ?", tasks[0], key.UserId, publicModel, "")
	err := db.Where("operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ? AND public_model = ?",
		holds[0], tasks[0], key.UserId, key.Id, publicModel).Where("workbench_task_id IN (?)", ordinaryTask).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, http.StatusConflict
	}
	if err != nil {
		return nil, nil, http.StatusServiceUnavailable
	}
	if row.Status != model.ZTAPISettlementReserved || row.Dispatched || !workbenchDispatchID.MatchString(row.WorkbenchBatchID) || row.WorkbenchMessages != messages ||
		row.TokenUnlimited || row.TokenReservedQuota != row.ReservedQuota || row.WorkbenchOutboundMax < 1 {
		return nil, nil, http.StatusConflict
	}
	var price relaycommon.ZTAPIPublicationSnapshot
	if common.DecodeJsonStrict(strings.NewReader(row.PriceSnapshotJSON), &price) != nil || price.PriceSourceID <= 0 || price.PriceSourceVersion == 0 {
		return nil, nil, http.StatusConflict
	}
	return &row, &price, http.StatusOK
}

func workbenchOwnedFrozenPrice(c *gin.Context, key *model.Token, pin WorkbenchAcceptanceModel, active *relaycommon.ZTAPIPublicationSnapshot, messages bool) (*relaycommon.ZTAPIPublicationSnapshot, int) {
	row, price, status := readWorkbenchOwnedPrice(c, key, active.PublicName, messages)
	if status != http.StatusOK {
		return nil, status
	}
	if price.PublicName != active.PublicName ||
		price.PublicationID != active.PublicationID || price.SourceModel != active.SourceModel || price.AuthorizedGroup != active.AuthorizedGroup ||
		!slices.Equal(price.AllowedChannelIDs, []int{pin.ChannelID}) || price.Version < pin.Version || price.Version > active.Version ||
		price.PriceSourceID <= 0 || price.PriceSourceVersion == 0 {
		return nil, http.StatusConflict
	}
	if price.WorkbenchSnapshotID == 0 {
		// Pre-M2 holds are usable only when the current authority reproduces
		// their exact legacy price JSON without the new Workbench-only field.
		legacy := active.Clone()
		legacy.WorkbenchSnapshotID = 0
		raw, err := common.Marshal(legacy)
		if err != nil || string(raw) != row.PriceSnapshotJSON {
			return nil, http.StatusConflict
		}
	} else if price.WorkbenchSnapshotID < pin.SnapshotID || price.WorkbenchSnapshotID > active.WorkbenchSnapshotID ||
		(price.GuardSnapshotID != 0 && price.GuardSnapshotID != price.WorkbenchSnapshotID) {
		return nil, http.StatusConflict
	}
	if _, err := service.ZTAPIWorkbenchQuote(price, 1024, 2048); err != nil ||
		pin.Execution.UsesInlineImages() && !service.ZTAPIWorkbenchImagePricingEligible(price) ||
		helper.ValidateZTAPIMappedPriceRoute(price, pin.ChannelID, pin.UpstreamOrigin, pin.Execution.UpstreamModel) != nil {
		return nil, http.StatusConflict
	}
	return price, http.StatusOK
}

func (p workbenchAcceptancePolicy) selectedChannelGate(c *gin.Context) {
	snapshot := relaycommon.GetZTAPIPublicationSnapshot(c)
	if snapshot == nil {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	requestPin := p.requestPin(c, snapshot.PublicName)
	pin := requestPin.pin
	if pin.ChannelID < 1 || (!p.followsWorkbenchPublication() && snapshot.Version != pin.Version) ||
		!slices.Contains(snapshot.AllowedChannelIDs, pin.ChannelID) ||
		common.GetContextKeyInt(c, constant.ContextKeyChannelId) != pin.ChannelID {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if p.jointExecution {
		execution, ok := model.ZTAPIWorkbenchExecutionFromContext(c.Request.Context())
		if !ok || pin.Execution == nil {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		expected := bindWorkbenchUpstream(pin)
		if p.followsWorkbenchPublication() {
			expected.PriceSourceID, expected.PriceSourceVersion = snapshot.PriceSourceID, snapshot.PriceSourceVersion
		}
		channelOK := false
		if requestPin.frozen.ID != 0 {
			channel, err := model.ZTAPIWorkbenchFrozenDirectChannel(c.Request.Context(), requestPin.frozen, snapshot.AuthorizedGroup, pin.ChannelID)
			channelOK = err == nil && jointWorkbenchChannelMatches(channel, pin)
		} else {
			channelOK = p.jointDirectRoute(c, pin, snapshot.AuthorizedGroup)
		}
		if execution != expected ||
			execution.UsesInlineImages() && !service.ZTAPIWorkbenchImagePricingEligible(snapshot) ||
			!channelOK || !jointSelectedChannelMatches(c, pin) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
	}
	if pin.UpstreamOrigin != "" {
		setting, ok := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
		origin := strings.TrimSuffix(common.GetContextKeyString(c, constant.ContextKeyChannelBaseUrl), "/")
		key := common.GetContextKeyString(c, constant.ContextKeyChannelKey)
		if !ok || setting.Proxy != "" || common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey) ||
			origin != pin.UpstreamOrigin || key == "" || subtle.ConstantTimeCompare([]byte(common.HashZTAPIKey(key)), []byte(pin.CredentialSHA256)) != 1 {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
	}
	c.Next()
}

func (p workbenchAcceptancePolicy) createTaskKey(c *gin.Context) {
	var policy struct {
		Name               string `json:"name"`
		Status             int    `json:"status"`
		ExpiredTime        int64  `json:"expired_time"`
		RemainQuota        int64  `json:"remain_quota"`
		UnlimitedQuota     bool   `json:"unlimited_quota"`
		ModelLimitsEnabled bool   `json:"model_limits_enabled"`
		ModelLimits        string `json:"model_limits"`
		Group              string `json:"group"`
		CrossGroupRetry    bool   `json:"cross_group_retry"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	data, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.Status(http.StatusRequestEntityTooLarge)
		return
	}
	if common.RejectDuplicateJsonObjectMembers(bytes.NewReader(data)) != nil ||
		common.DecodeJsonStrict(bytes.NewReader(data), &policy) != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	user, ok := p.allowedAccount(c.GetInt("id"))
	now := time.Now().Unix()
	if !ok || !p.usableModel(c, policy.ModelLimits, user.Group) || !workbenchAcceptanceKeyName.MatchString(policy.Name) ||
		policy.Status != common.TokenStatusEnabled || policy.ExpiredTime <= now || policy.ExpiredTime > now+11400 ||
		policy.RemainQuota < 1 || policy.RemainQuota > min(int64(user.Quota), workbenchAcceptanceKeyLimit) ||
		policy.UnlimitedQuota || !policy.ModelLimitsEnabled || policy.Group != "" || policy.CrossGroupRetry {
		c.Status(http.StatusForbidden)
		return
	}
	body, err := common.Marshal(policy)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	c.Request.ContentLength = int64(len(body))
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	controller.AddWorkbenchToken(c)
}

// MountZTAPIWorkbenchAcceptance exposes only the desktop contract, not the general API.
func MountZTAPIWorkbenchAcceptance(r gin.IRouter, config WorkbenchAcceptanceConfig) error {
	p, err := newWorkbenchAcceptancePolicy(config)
	if err != nil {
		return err
	}
	r.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	r.GET("/.well-known/ztapi-workbench", func(c *gin.Context) {
		dispatch := "locked"
		if !config.Locked {
			for _, id := range config.UserIDs {
				if user, ok := p.allowedAccount(id); ok {
					for name := range p.models {
						if p.usableModel(c, name, user.Group) {
							dispatch = "enabled"
						}
					}
				}
			}
		}
		manifest := gin.H{"protocol": "ztapi-workbench-first-party-v1", "budget": "wire-bound-v1",
			"mode": "acceptance", "dispatch": dispatch}
		if dispatch == "enabled" {
			manifest["stream"] = workbenchProvisionalStream
		}
		if config.LoginOnly {
			manifest["auth"] = "enabled"
		}
		c.JSON(http.StatusOK, manifest)
	})
	if config.Locked && !config.LoginOnly {
		return nil
	}
	api := r.Group("/api", middleware.GlobalAPIRateLimit(), middleware.BodyStorageCleanup())
	api.POST("/auth/login", middleware.CriticalRateLimit(), middleware.AnonymousRequestBodyLimit(), controller.ZTAPILogin)
	api.POST("/auth/refresh", middleware.ZTAPIRefreshRateLimit(), middleware.AnonymousRequestBodyLimit(), controller.ZTAPIRefresh)
	api.POST("/auth/logout", controller.ZTAPILogout)
	self := api.Group("", middleware.ZTAPIUserAuth(), p.accountGate)
	self.GET("/auth/session", controller.ZTAPISession)
	self.GET("/user/self", p.accountSnapshot)
	self.GET("/user/models", p.accountCatalog(config.LoginOnly, true, false))
	if !config.LoginOnly && workbenchRC45ZkSyncEnabled() {
		self.GET("/workbench/zk-sync/slot", controller.GetZTAPIWorkbenchZkSyncSlot)
		self.PUT("/workbench/zk-sync/slot", controller.PutZTAPIWorkbenchZkSyncSlot)
	}
	if config.LoginOnly {
		return nil
	}
	self.POST("/token/", p.createTaskKey)
	tokenRoute := self.Group("/token/:id", p.taskKeyGate)
	tokenRoute.GET("", controller.GetToken)
	tokenRoute.DELETE("", controller.DeleteToken)
	budget := r.Group("", middleware.BodyStorageCleanup())
	mountWorkbenchBudgetRoutesWithSelection(budget, config.TaskLimitQuota, []gin.HandlerFunc{p.dispatchGate}, p.selectedChannelGate)
	return nil
}

func (p workbenchAcceptancePolicy) accountSnapshot(c *gin.Context) {
	user, ok := p.allowedAccount(c.GetInt("id"))
	if !ok {
		c.Status(http.StatusForbidden)
		return
	}
	common.ApiSuccess(c, gin.H{"id": user.Id, "quota": user.Quota})
}

func (p workbenchAcceptancePolicy) accountCatalog(empty, projectTools, marketHealth bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := p.allowedAccount(c.GetInt("id"))
		if !ok {
			c.Status(http.StatusForbidden)
			return
		}
		if empty {
			c.JSON(http.StatusOK, gin.H{"success": true, "data": []string{}, "catalog": []gin.H{}})
			return
		}
		var result gin.H
		err := p.withCatalogRead(c, func() error {
			var err error
			result, err = p.readAccountCatalog(c, user, projectTools, marketHealth)
			return err
		})
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

func (p workbenchAcceptancePolicy) readAccountCatalog(c *gin.Context, user *model.User, projectTools, marketHealth bool) (gin.H, error) {
	load := model.ListZTAPIPublicCatalogAndRuntime
	if p.followsWorkbenchPublication() {
		load = func() ([]model.ZTAPIPublicCatalogItem, map[string]model.ZTAPIRuntimePublication, error) {
			return model.ListZTAPIWorkbenchCurrentCatalog(c.Request.Context())
		}
	}
	catalog, runtimeByName, err := load()
	if err != nil {
		return nil, err
	}
	if p.qianxing != nil {
		if _, err := p.qianxingPairs(c); err != nil {
			return nil, err
		}
	}
	var preloaded map[string]model.ZTAPIRuntimePublication
	if p.jointExecution {
		preloaded = runtimeByName
	}
	rows, ids := make([]gin.H, 0), make([]string, 0)
	visible := model.FilterZTAPIPublicCatalogByGroups(catalog, []string{user.Group})
	for _, item := range visible {
		if p.jointExecution && !projectTools {
			continue
		}
		snapshot := p.readUsableModelSnapshot(c, item.ModelName, user.Group, preloaded)
		if snapshot == nil {
			continue
		}
		contract := "ztapi-workbench-" + p.modelProtocol(item.ModelName) + "-v1"
		workbench := gin.H{"contract": contract, "project_tools": projectTools,
			"reasoning": model.ZTAPIWorkbenchSupportsReasoning(runtimeByName[item.ModelName].SourceModel)}
		if p.jointExecution {
			pin := p.requestPin(c, item.ModelName).pin
			execution := pin.Execution
			workbench["role"] = execution.Role
			workbench["reasoning"] = model.ZTAPIWorkbenchSupportsReasoning(execution.SourceModel)
			if p.generationControls && projectTools {
				// With extra V2 levels, omit the optional legacy catalog filter.
				// RC53/54 then use the V1 trio and RC55 uses the exact V2 list.
				if efforts := workbenchPinnedEfforts(pin); len(efforts) != 0 && len(workbenchPinnedV2Efforts(pin)) == len(efforts) {
					workbench["reasoning_efforts"] = efforts
				}
			}
			if execution.ImageProbeBodySHA256 == "" {
				if tokens := model.WorkbenchPublishedContext(execution.SourceModel); tokens > 0 {
					workbench["context_window_tokens"] = tokens
					workbench["context_window_source"] = "publisher"
				}
			}
			if !common.ZTAPIRC70TextOnlyPublic(item.ModelName) && execution.ImageInputs == model.ZTAPIWorkbenchInlineImageInputs && execution.ImageProbeBodySHA256 == "" {
				workbench["image_inputs"] = execution.ImageInputs
			}
			if execution.UsesNativeClaudeMessages() && execution.ImageProbeBodySHA256 == "" {
				workbench["messages_thinking"] = "native-v1"
				if projectTools && slices.Contains(item.SupportedEndpointTypes, constant.EndpointTypeAnthropic) {
					p.projectPromptCache(c, user.Id, workbench, runtimeByName[item.ModelName], snapshot)
				}
			}
		}
		ids = append(ids, item.ModelName)
		_, vision := workbench["image_inputs"]
		rows = append(rows, gin.H{"model_name": item.ModelName, "modality": item.Modality, "supports_vision": vision,
			"supported_endpoint_types": item.SupportedEndpointTypes, "workbench": workbench})
	}
	result := gin.H{"success": true, "data": ids, "catalog": rows}
	if marketHealth {
		market, err := model.ZTAPIWorkbenchMarket(c.Request.Context())
		if err != nil {
			return nil, err
		}
		result["market"] = market
	} else if p.jointExecution {
		market := make([]model.ZTAPIWorkbenchMarketItem, 0, len(visible))
		for _, item := range visible {
			market = append(market, model.ZTAPIWorkbenchMarketItem{ModelName: item.ModelName, Modality: item.Modality})
		}
		result["market"] = market
	}
	return result, nil
}

func (p workbenchAcceptancePolicy) taskKeyGate(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id < 1 || strings.Contains(c.Param("id"), "+") {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if _, ok := p.ownedTaskKey(c, id); !ok {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	c.Next()
}
