package main

const astraModelSlug = "zt-gpt-6.3-astra"

// Only capabilities verified for the published ZTAPI route belong here.
const astraModelInfo = `{
  "slug": "` + astraModelSlug + `",
  "display_name": "ZTAPI GPT-6.3 Astra",
  "description": "ZTAPI model for complex coding tasks",
  "default_reasoning_level": "medium",
  "supported_reasoning_levels": [
    {"effort": "low", "description": "Fast reasoning"},
    {"effort": "medium", "description": "Balanced reasoning"},
    {"effort": "high", "description": "Deep reasoning"},
    {"effort": "xhigh", "description": "Extended reasoning"},
    {"effort": "max", "description": "Maximum reasoning"}
  ],
  "shell_type": "unified_exec",
  "visibility": "list",
  "supported_in_api": true,
  "priority": 1,
  "base_instructions": "You are a coding assistant. Inspect the codebase before making changes and verify the result.",
  "supports_reasoning_summaries": false,
  "supports_reasoning_summary_parameter": false,
  "support_verbosity": false,
  "apply_patch_tool_type": "freeform",
  "truncation_policy": {"mode": "tokens", "limit": 10000},
  "supports_parallel_tool_calls": false,
  "experimental_supported_tools": [],
  "input_modalities": ["text", "image"],
  "supports_search_tool": false
}`
