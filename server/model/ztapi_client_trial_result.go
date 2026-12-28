package model

// Only the audited supplemental grant for this campaign changes the clock.
// An ordinary credit, a matching balance or a task retry is not an enrollment.
func (p *ZTAPIClientTrial) isResultTrial() bool {
	return p != nil && p.Batch == ZTAPIClientTrialBatch && p.Slot >= 1 && p.Slot <= 10 &&
		p.UserID > 0 && p.UserID != 107 && p.UserID != 402 && p.UserID != 403 &&
		p.GrantQuota == trialExpandedQuota && p.WorkbenchClientOnly && p.AllowedModels == ztapiClientTrialModels
}
