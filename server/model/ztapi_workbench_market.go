package model

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

const workbenchSignalFreshness = 15 * time.Minute

type ZTAPIWorkbenchMarketItem struct {
	ModelName      string `json:"model_name"`
	Modality       string `json:"modality"`
	Signal         string `json:"signal"`
	SupportsVision bool   `json:"supports_vision"`
}

// ZTAPIWorkbenchMarket projects existing health evidence, without running a
// probe or enabling health admission on the workbench process.
func ZTAPIWorkbenchMarket(ctx context.Context) ([]ZTAPIWorkbenchMarketItem, error) {
	if DB == nil {
		return nil, errors.New("workbench market database unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	if _, ok := ctx.Value(workbenchCatalogReadKey{}).(*gorm.DB); ok {
		return workbenchMarketSnapshot(workbenchCatalogDB(ctx), time.Now())
	}
	return workbenchMarket(ctx, DB, time.Now())
}

func workbenchMarket(ctx context.Context, db *gorm.DB, now time.Time) ([]ZTAPIWorkbenchMarketItem, error) {
	var rows []ZTAPIWorkbenchMarketItem
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		rows, err = workbenchMarketSnapshot(tx, now)
		return err
	}, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func workbenchMarketSnapshot(tx *gorm.DB, now time.Time) ([]ZTAPIWorkbenchMarketItem, error) {
	pubs, err := workbenchMarketPublications(tx)
	if err != nil {
		return nil, err
	}
	signals, err := workbenchModelSignals(tx, pubs, now)
	if err != nil {
		return nil, err
	}
	rows := make([]ZTAPIWorkbenchMarketItem, 0, len(pubs))
	for _, pub := range pubs {
		rows = append(rows, ZTAPIWorkbenchMarketItem{ModelName: pub.PublicName, Modality: pub.Modality, Signal: signals[pub.PublicName], SupportsVision: pub.Modality == ZTAPIModalityText && (common.ZTAPIRC70SupportsVision(pub.PublicName, pub.SourceModel) || types.QianxingGeminiBinding(pub.SourceModel, pub.PublicName, pub.AllowedChannelIDs))})
	}
	return rows, nil
}

func workbenchMarketPublications(db *gorm.DB) ([]ZTAPIRuntimePublication, error) {
	// A newer publisher can have policies this Workbench cannot quote. Only
	// the read-only market uses these identities; execution still validates pricing.
	var snapshots []ZTAPIModelPublicationSnapshot
	err := db.Table("ztapi_model_publication_snapshots AS s").
		Select("s.model_config_id, s.model_version, s.public_name, s.source_model, s.protocol, s.provider_family, s.enabled_groups, s.allowed_channel_ids, s.image_protocol_contract_json").
		Joins(`JOIN ztapi_model_configs AS c ON c.publication_snapshot_id = s.id
			AND c.id = s.model_config_id AND c.version = s.model_version
			AND c.source_model = s.source_model AND c.protocol = s.protocol AND c.provider_family = s.provider_family`).
		Where("c.published = ?", true).Order("s.public_name").Scan(&snapshots).Error
	if err != nil {
		return nil, err
	}
	pubs := make([]ZTAPIRuntimePublication, 0, len(snapshots))
	seen := make(map[string]bool, len(snapshots))
	for _, snapshot := range snapshots {
		if snapshot.PublicName == "" || seen[snapshot.PublicName] {
			return nil, errors.New("invalid workbench market publication identity")
		}
		seen[snapshot.PublicName] = true
		modality := ZTAPIModelModality(snapshot.SourceModel)
		if NanoSKU(snapshot.PublicName) {
			if snapshot.PublicName != "zt-"+snapshot.SourceModel || snapshot.AllowedChannelIDs != "[16]" || !NanoAvailable(db, snapshot.PublicName) {
				continue
			}
			modality = ZTAPIModalityImage
		}
		// A published image contract is authoritative for models added by a
		// newer publisher than the Workbench execution process.
		if snapshot.ImageProtocolContractJSON != "" {
			modality = ZTAPIModalityImage
		}
		pubs = append(pubs, ZTAPIRuntimePublication{
			ModelConfigID: snapshot.ModelConfigID, Version: snapshot.ModelVersion,
			PublicName: snapshot.PublicName, SourceModel: snapshot.SourceModel, Modality: modality,
			Protocol: snapshot.Protocol, ProviderFamily: snapshot.ProviderFamily,
			Groups: snapshot.Groups(), AllowedChannelIDs: snapshot.ChannelIDs(),
		})
	}
	return pubs, nil
}

func workbenchMarketTrustedRoutes(db *gorm.DB, pubs []ZTAPIRuntimePublication) (map[int]map[int]bool, error) {
	sources := make([]string, 0, len(pubs))
	bySource := make(map[string]*ZTAPIRuntimePublication, len(pubs))
	channelIDs := make([]int, 0)
	seen := make(map[int]bool)
	for i := range pubs {
		pub := &pubs[i]
		if len(pub.AllowedChannelIDs) == 0 || validateZTAPIPublicationGroups(pub.Groups) != nil {
			continue
		}
		sources = append(sources, pub.SourceModel)
		bySource[pub.SourceModel] = pub
		for _, channelID := range pub.AllowedChannelIDs {
			if !seen[channelID] {
				seen[channelID] = true
				channelIDs = append(channelIDs, channelID)
			}
		}
	}
	eligible := make(map[int]map[int]bool, len(pubs))
	if len(channelIDs) == 0 {
		return eligible, nil
	}
	var routes []struct {
		Authority ztapiRouteAuthority `gorm:"embedded"`
		Model     string
		Group     string
	}
	// Match the publication gate's route authority without loading prices,
	// channel credentials, or re-running discovery.
	if err := db.Table("abilities").
		Select("abilities.*, channels.type AS channel_type, channels.base_url, channels.ztapi_managed, channels.ztapi_family").
		Joins("JOIN channels ON channels.id = abilities.channel_id").
		Where("abilities.model IN ? AND abilities.channel_id IN ? AND abilities.enabled = ? AND channels.status = ?",
			sources, channelIDs, true, common.ChannelStatusEnabled).
		Scan(&routes).Error; err != nil {
		return nil, err
	}
	for _, route := range routes {
		pub := bySource[route.Model]
		channelID := route.Authority.ChannelID
		if pub == nil || !slices.Contains(pub.Groups, route.Group) || !slices.Contains(pub.AllowedChannelIDs, channelID) {
			continue
		}
		if !ztapiRouteMatchesEvidence(route.Authority, &ZTAPIModelConfig{
			SourceModel: pub.SourceModel, Protocol: pub.Protocol, ProviderFamily: pub.ProviderFamily,
		}) {
			continue
		}
		if eligible[pub.ModelConfigID] == nil {
			eligible[pub.ModelConfigID] = make(map[int]bool)
		}
		eligible[pub.ModelConfigID][channelID] = true
	}
	return eligible, nil
}

func workbenchModelSignals(db *gorm.DB, pubs []ZTAPIRuntimePublication, now time.Time) (map[string]string, error) {
	signals := make(map[string]string)
	if len(pubs) == 0 {
		return signals, nil
	}
	eligible, err := workbenchMarketTrustedRoutes(db, pubs)
	if err != nil {
		return nil, err
	}
	for _, pub := range pubs {
		source := sampleSourceForPublicModel(pub.PublicName)
		channel := sampleRouteChannel(source)
		if channel == 0 || !eligible[pub.ModelConfigID][channel] {
			continue
		}
		// Sample-priced dispatch requires the exact singleton frozen route.
		// Remove only the blocked channel, never an unrelated eligible route.
		if pub.SourceModel != source || len(pub.AllowedChannelIDs) != 1 {
			delete(eligible[pub.ModelConfigID], channel)
			continue
		}
		ready, err := xcloudSampleRouteReadyReadOnly(db, source, channel, now)
		if err != nil {
			return nil, err
		}
		if !ready {
			delete(eligible[pub.ModelConfigID], channel)
		}
	}
	ids := make([]int, 0, len(pubs))
	byID := make(map[int]*ZTAPIRuntimePublication, len(pubs))
	for i := range pubs {
		pub := &pubs[i]
		ids = append(ids, pub.ModelConfigID)
		byID[pub.ModelConfigID] = pub
	}
	var routes []struct {
		ModelID       int
		CircuitOpen   bool
		ConfigVersion uint64
		ChannelID     int
		PublicModel   string
		Modality      string
		LastSuccess   uint64
		LastProblem   uint64
	}
	err = db.Table("ztapi_health_states AS s").
		Select(`s.model_id, s.open AS circuit_open, COALESCE(e.config_version, 0) AS config_version,
			COALESCE(e.channel_id, 0) AS channel_id, COALESCE(e.public_model, '') AS public_model, COALESCE(e.modality, '') AS modality,
			MAX(CASE WHEN e.result = 'success' AND (e.modality = 'text' OR e.result_valid = ?) THEN e.completion_sequence ELSE 0 END) AS last_success,
			MAX(CASE WHEN e.result IN ('failure', 'suspected') THEN e.completion_sequence ELSE 0 END) AS last_problem`, true).
		Joins(`LEFT JOIN ztapi_health_events AS e ON e.model_id = s.model_id AND e.generation = s.generation
			AND e.completed_at BETWEEN ? AND ? AND e.stale_generation = ? AND e.source IN ?
			AND e.result IN ?`, now.Add(-workbenchSignalFreshness).Unix(), now.Unix(), false,
			[]string{"real", "probe"}, []string{"success", "failure", "suspected"}).
		Where("s.model_id IN ?", ids).
		Group("s.model_id, s.open, e.config_version, e.channel_id, e.public_model, e.modality").Scan(&routes).Error
	if err != nil {
		return nil, err
	}
	type evidence struct{ open, recentProblem, recovered bool }
	byModel := make(map[int]evidence, len(pubs))
	for _, route := range routes {
		pub := byID[route.ModelID]
		observed := byModel[route.ModelID]
		observed.open = observed.open || route.CircuitOpen
		if route.ConfigVersion == pub.Version && route.PublicModel == pub.PublicName && route.Modality == pub.Modality &&
			eligible[route.ModelID][route.ChannelID] {
			observed.recentProblem = observed.recentProblem || route.LastProblem > 0
			observed.recovered = observed.recovered || route.LastSuccess > route.LastProblem
		}
		byModel[route.ModelID] = observed
	}
	for _, pub := range pubs {
		observed := byModel[pub.ModelConfigID]
		signals[pub.PublicName] = "unavailable"
		if len(eligible[pub.ModelConfigID]) > 0 && !observed.open && (!observed.recentProblem || observed.recovered) {
			signals[pub.PublicName] = "available"
		}
	}
	return signals, nil
}
