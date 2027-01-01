package model

type workbenchVisionAdmission struct {
	minInputTokensPerImage int
	canonicalReceipt       string
}

const (
	workbenchClaudeImageTokenFloor = 6656
	workbenchKimiImageTokenFloor   = 8192
	workbenchGPTImageTokenFloor    = 12288
	// A provisional reserve floor for the future bridge specs, not metering evidence.
	workbenchFutureImageTokenFloor = 12288
)

// Retain canonical settled receipts where already pinned. Other approved
// routes require an independently reviewed image digest in the trusted config;
// the route spec alone is not an attestation.
var approvedWorkbenchVisionRoutes = map[workbenchRouteKey]workbenchVisionAdmission{
	{"zt-claude-fable-5", 2}:         {workbenchClaudeImageTokenFloor, "eaf5feadf0695da207d96bb4905c60f08f76b952ff40b94ad506ab7ed1d8c1c4"},
	{"zt-claude-fable-5-1", 4}:       {workbenchClaudeImageTokenFloor, "38c6118c242f69b777702ae497e4c5f8e1fb9ddcaea85eea43f11892f0b58bb6"},
	{"zt-claude-fable-5-2", 4}:       {workbenchClaudeImageTokenFloor, "1432d1fd4ae42d824f09006db51e044d01598a967ed525c6a86f0bf7a505372e"},
	{"zt-claude-haiku-4.5", 2}:       {workbenchClaudeImageTokenFloor, "a6ce57d164035be3cdf2fe3cd27c5c66ecf547e46826e1a18bed453995b69f2b"},
	{"zt-claude-haiku-5.5", 4}:       {workbenchClaudeImageTokenFloor, "d907fbbba41119f4c8a33a69d0b76865fd07a2c8f82286ad60c0a00372140c1a"},
	{"zt-claude-opus-4.6", 2}:        {workbenchClaudeImageTokenFloor, "04ac91faedb12ce5da59c957a18276b849286184816aec224bed9f677a93c31c"},
	{"zt-claude-opus-4.7", 2}:        {workbenchClaudeImageTokenFloor, "926c816033982186bfb1832752c70611713c971d8c0290ae24a1ef7471285919"},
	{"zt-claude-opus-4.8", 2}:        {workbenchClaudeImageTokenFloor, "6b6d0f5832222e02506c18fd8a67f61c27a9bf38289ad12e4d5fcbabef1dd41d"},
	{"zt-claude-opus-5", 2}:          {workbenchClaudeImageTokenFloor, "641493ff8abfd68c9cfad8bb940814d80f062ffc2298c92b5d018ba6b4a0089e"},
	{"zt-claude-opus-5.5", 2}:        {workbenchClaudeImageTokenFloor, "09d41b9982a8f0d89cca5cffea34a3aa74f2d3a91dcbcb3c7e5de3ad60d39fb3"},
	{"zt-claude-sonnet-4.6", 2}:      {workbenchClaudeImageTokenFloor, "381b5803fea954524ccdd503b6f96047ab91d8c2f101575f8e005e5954eade29"},
	{"zt-claude-sonnet-5", 2}:        {workbenchClaudeImageTokenFloor, "fe74e6116f2f9adf0e25909d291a5741477c77b4cc44d6adf6030a5b0554626f"},
	{"zt-claude-sonnet-5.5", 2}:      {minInputTokensPerImage: workbenchClaudeImageTokenFloor},
	{"zt-claude-sonnet-5.5", 4}:      {minInputTokensPerImage: workbenchClaudeImageTokenFloor},
	{"zt-gpt-6.1-sol", 2}:            {minInputTokensPerImage: 4784}, // Existing R3 contract.
	{"zt-gpt-6.1-terra", 7}:          {workbenchGPTImageTokenFloor, "ddc8ff848d90bc443a10c01dd8eaa0ab4fc7071abc5939d094d13ada1e2f8f4a"},
	{"zt-gpt-6.2-astra", 7}:          {workbenchGPTImageTokenFloor, "0b9aec9c9146fd632caa6eee174f2a55b2a28e245eafd42430e8e47f80c77955"},
	{"zt-gpt-6.2-sol", 7}:            {workbenchGPTImageTokenFloor, "762709879d93334e28e3ff2ae9b0cd46e3b45be859b01386080b03fde1e611b1"},
	{"zt-gpt-5.6-luna", 2}:           {minInputTokensPerImage: workbenchGPTImageTokenFloor},
	{"zt-gpt-5.6-sol", 2}:            {workbenchGPTImageTokenFloor, "0c3f9a00a23f5f74421ebcf04ca54de898e8e40e82c35b6f14150f04875ecbef"},
	{"zt-gpt-5.6-terra", 2}:          {workbenchGPTImageTokenFloor, "c429fd2543c6ea86ace008b207c473b2e5af3629d33aeacb2abf8667dbf88e7d"},
	{"zt-gpt-6-astra", 2}:            {minInputTokensPerImage: workbenchGPTImageTokenFloor},
	{"zt-gpt-6-luna", 2}:             {workbenchGPTImageTokenFloor, "ca28c487c0d77f034fb29187e39696c31f1a55a823fd088f7e5d08fcb0656d48"},
	{"zt-gpt-6-sol", 2}:              {minInputTokensPerImage: workbenchGPTImageTokenFloor},
	{"zt-gpt-6.1-terra", 2}:          {workbenchGPTImageTokenFloor, "43148bd477aa53f83bc9700760dcd524eb4e2ad412d19564ef5283e3076d4357"},
	{"zt-gpt-6.2-astra", 2}:          {workbenchGPTImageTokenFloor, "3a575f2af4e84de8ac34933e228b1d4b12f366d65541f4f8bb17be2bd1e1862b"},
	{"zt-gpt-6.2-sol", 2}:            {workbenchGPTImageTokenFloor, "9a6e9142c52c5452a7a6522a9bbcd41a6b8c1451f35531c8de7d6465f160b4d9"},
	{"zt-kimi-k2.5", 2}:              {minInputTokensPerImage: workbenchKimiImageTokenFloor},
	{"zt-gemini-3-flash-preview", 2}: {minInputTokensPerImage: workbenchFutureImageTokenFloor},
	{"zt-gemini-3.1-pro-preview", 2}: {minInputTokensPerImage: workbenchFutureImageTokenFloor},
	{"zt-gemini-3.5-flash", 2}:       {minInputTokensPerImage: workbenchFutureImageTokenFloor},
	{"zt-gemini-4-neon", 4}:          {minInputTokensPerImage: workbenchFutureImageTokenFloor},
	{"zt-qwen-3.7-max", 2}:           {minInputTokensPerImage: workbenchFutureImageTokenFloor},
	{"zt-qwen-3.8-max", 2}:           {minInputTokensPerImage: workbenchFutureImageTokenFloor},
}

// ApprovedWorkbenchVisionReceipt checks a static route safety contract, not a
// publication or price snapshot. The legacy counters are intentionally unused.
func ApprovedWorkbenchVisionReceipt(public string, channel int, _ int64, _ uint64, e ZTAPIWorkbenchExecution) bool {
	if e.IsRC39VisionMetering() || e.ImageProbeBodySHA256 != "" {
		return false
	}
	if !e.UsesInlineImages() {
		return e.noImagePolicy()
	}
	if e.PinnedUpstreamOrigin == ztapiWorkbenchQianxingOrigin {
		family, ok := ApprovedJointPlatformExecutionPin(public, channel, e.PinnedUpstreamOrigin, e)
		floor := workbenchClaudeImageTokenFloor
		if family == ZTAPIProviderGoogle {
			floor = workbenchFutureImageTokenFloor
		}
		if family == ZTAPIProviderOpenAI {
			floor = workbenchGPTImageTokenFloor
			if e.SourceModel == "gpt-6.1-sol" {
				floor = 4784
			}
		}
		return ok && e.MaxInputTokensPerImage >= floor && e.hasIndependentImageReceipt() &&
			e.ImageReceiptSHA256 == QianxingWorkbenchImageReceipt(e.SourceModel)
	}
	approved, ok := approvedWorkbenchVisionRoutes[workbenchRouteKey{public, channel}]
	return ok && e.MaxInputTokensPerImage >= approved.minInputTokensPerImage && e.hasIndependentImageReceipt() &&
		(approved.canonicalReceipt == "" || approved.canonicalReceipt == e.ImageReceiptSHA256)
}

func (e ZTAPIWorkbenchExecution) hasIndependentImageReceipt() bool {
	const zeroDigest = "0000000000000000000000000000000000000000000000000000000000000000"
	return e.ReceiptSHA256 != zeroDigest && e.ImageReceiptSHA256 != zeroDigest &&
		e.ImageReceiptSHA256 != e.ReceiptSHA256 &&
		workbenchHashPattern.MatchString(e.ReceiptSHA256) && workbenchHashPattern.MatchString(e.ImageReceiptSHA256)
}
