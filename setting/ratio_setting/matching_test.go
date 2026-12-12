package ratio_setting

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormatMatchingModelNameDoesNotStripBase(t *testing.T) {
	assert.Equal(t, "qwen3-max@thinking:on", FormatMatchingModelName("qwen3-max@thinking:on"))
	assert.Equal(t, "claude-3-7-sonnet-thinking", FormatMatchingModelName("claude-3-7-sonnet-thinking"))
	assert.Equal(t, "gemini-2.5-flash-thinking-*", FormatMatchingModelName("gemini-2.5-flash-thinking-8192"))
	assert.Equal(t, "gpt-4-gizmo-*", FormatMatchingModelName("gpt-4-gizmo-abc"))
}

func TestRoutingMatchModelNameStripsThenWildcards(t *testing.T) {
	assert.Equal(t, "qwen3-max", RoutingMatchModelName("qwen3-max@thinking:on@temperature:0.2"))
	assert.Equal(t, "claude-3-7-sonnet", RoutingMatchModelName("claude-3-7-sonnet-thinking"))
	assert.Equal(t, "gemini-2.5-flash-thinking-*", RoutingMatchModelName("gemini-2.5-flash-thinking-8192"))
	assert.Equal(t, "gpt-5.1-codex-max", RoutingMatchModelName("gpt-5.1-codex-max"))

	geminiSettings := model_setting.GetGeminiSettings()
	old := geminiSettings.ThinkingAdapterEnabled
	geminiSettings.ThinkingAdapterEnabled = true
	t.Cleanup(func() { geminiSettings.ThinkingAdapterEnabled = old })
	assert.Equal(t, "gemini-2.5-flash", RoutingMatchModelName("gemini-2.5-flash-thinking-8192"))
}

func TestRoutingMatchModelNamePreservesExemptAtName(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	original := append([]string(nil), settings.ThinkingModelBlacklist...)
	t.Cleanup(func() { settings.ThinkingModelBlacklist = original })
	settings.ThinkingModelBlacklist = append(original, "re:.*@sha256:.*")

	assert.Equal(t, "opaque@sha256:deadbeef", RoutingMatchModelName("opaque@sha256:deadbeef"))
	assert.Equal(t, "kimi-k2-thinking", RoutingMatchModelName("kimi-k2-thinking"))
}

func TestResolveExactMatchBeatsWildcardAcrossModelNames(t *testing.T) {
	userGroupRatios := map[string]map[string]float64{
		"default": {
			"*":      2.0,
			"gpt-4o": 0.5,
		},
	}
	ratio, source, overridden := ResolveEffectiveGroupRatio(userGroupRatios, nil, "default", "default", "gpt-4o@high", "gpt-4o")
	assert.True(t, overridden)
	assert.Equal(t, "user_group_model", source)
	assert.Equal(t, 0.5, ratio)

	// Exact match on first modelName still beats exact match on second modelName.
	userGroupRatios["default"]["gpt-4o@high"] = 1.25
	ratio, source, overridden = ResolveEffectiveGroupRatio(userGroupRatios, nil, "default", "default", "gpt-4o@high", "gpt-4o")
	assert.True(t, overridden)
	assert.Equal(t, "user_group_model", source)
	assert.Equal(t, 1.25, ratio)

	// Same exact-before-wildcard rule in ResolveUserChannelPriority.
	rules := map[string]map[string]dto.UserChannelPriorityRule{
		"default": {
			"*":      {ChannelIDs: []int{201}, Strict: false},
			"gpt-4o": {ChannelIDs: []int{101}, Strict: true},
		},
	}
	rule, ok := ResolveUserChannelPriority(rules, "default", "gpt-4o@high", "gpt-4o")
	assert.True(t, ok)
	assert.Equal(t, []int{101}, rule.ChannelIDs)
	assert.True(t, rule.Strict)
}

func TestResolveEffectiveGroupRatioPrecedenceAndValidation(t *testing.T) {
	origGroupRatio := GroupRatio2JSONString()
	origGroupGroupRatio := GroupGroupRatio2JSONString()
	origGroupModelRatio := GroupModelRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, UpdateGroupRatioByJSONString(origGroupRatio))
		require.NoError(t, UpdateGroupGroupRatioByJSONString(origGroupGroupRatio))
		require.NoError(t, UpdateGroupModelRatioByJSONString(origGroupModelRatio))
	})

	require.NoError(t, UpdateGroupRatioByJSONString(`{"default":1.5,"vip":2.0}`))
	require.NoError(t, UpdateGroupGroupRatioByJSONString(`{"vip":{"default":1.2}}`))
	require.NoError(t, UpdateGroupModelRatioByJSONString(`{"default":{"gpt-4o":0.8,"claude-*":0.9}}`))

	tests := []struct {
		name           string
		userGroupRatio map[string]map[string]float64
		legacyUser     map[string]float64
		userGroup      string
		usingGroup     string
		modelNames     []string
		wantRatio      float64
		wantSource     string
		wantOverridden bool
	}{
		{
			name: "tier 1 user x group x model wins over all",
			userGroupRatio: map[string]map[string]float64{
				"default": {"gpt-4o": 0.25},
				"*":       {"gpt-4o": 0.5},
			},
			userGroup:      "vip",
			usingGroup:     "default",
			modelNames:     []string{"gpt-4o"},
			wantRatio:      0.25,
			wantSource:     "user_group_model",
			wantOverridden: true,
		},
		{
			name: "tier 2 user x star x model wins over group_model",
			userGroupRatio: map[string]map[string]float64{
				"*": {"gpt-4o": 0.5},
			},
			userGroup:      "vip",
			usingGroup:     "default",
			modelNames:     []string{"gpt-4o"},
			wantRatio:      0.5,
			wantSource:     "user_model",
			wantOverridden: true,
		},
		{
			name:           "tier 3 group x model wins over group_group",
			userGroup:      "vip",
			usingGroup:     "default",
			modelNames:     []string{"gpt-4o"},
			wantRatio:      0.8,
			wantSource:     "group_model",
			wantOverridden: true,
		},
		{
			name:           "tier 4 group_group wins over group default",
			userGroup:      "vip",
			usingGroup:     "default",
			modelNames:     []string{"other-model"},
			wantRatio:      1.2,
			wantSource:     "group_group",
			wantOverridden: true,
		},
		{
			name:           "tier 5 group default fallback",
			userGroup:      "default",
			usingGroup:     "default",
			modelNames:     []string{"other-model"},
			wantRatio:      1.5,
			wantSource:     "group",
			wantOverridden: false,
		},
		{
			name: "zero ratio free model is valid override",
			userGroupRatio: map[string]map[string]float64{
				"default": {"gpt-4o": 0},
			},
			userGroup:      "default",
			usingGroup:     "default",
			modelNames:     []string{"gpt-4o"},
			wantRatio:      0,
			wantSource:     "user_group_model",
			wantOverridden: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ratio, source, overridden := ResolveEffectiveGroupRatio(
				tc.userGroupRatio, tc.legacyUser, tc.userGroup, tc.usingGroup, tc.modelNames...,
			)
			assert.Equal(t, tc.wantRatio, ratio)
			assert.Equal(t, tc.wantSource, source)
			assert.Equal(t, tc.wantOverridden, overridden)
		})
	}

	// Reject negative, NaN, and +Inf ratios.
	assert.Error(t, ValidateGroupModelRatioMap(map[string]map[string]float64{"default": {"gpt-4o": -0.1}}))
	assert.Error(t, ValidateGroupModelRatioMap(map[string]map[string]float64{"default": {"gpt-4o": math.NaN()}}))
	assert.Error(t, ValidateGroupModelRatioMap(map[string]map[string]float64{"default": {"gpt-4o": math.Inf(1)}}))
	assert.Error(t, CheckGroupModelRatio(`{"default":{"gpt-4o":-1}}`))
	assert.NoError(t, CheckGroupModelRatio(`{"default":{"gpt-4o":0}}`))
}

func TestResolveUserChannelPriorityPrecedence(t *testing.T) {
	rules := map[string]map[string]dto.UserChannelPriorityRule{
		"vip": {
			"gpt-4o": {ChannelIDs: []int{101}, Strict: true},
			"gpt-4*": {ChannelIDs: []int{102}, Strict: false},
			"*":      {ChannelIDs: []int{103}, Strict: false},
		},
		"*": {
			"gpt-4o": {ChannelIDs: []int{201}, Strict: true},
			"empty":  {ChannelIDs: nil, Strict: true},
			"*":      {ChannelIDs: []int{202}, Strict: false},
		},
	}

	// Exact group + exact model
	rule, ok := ResolveUserChannelPriority(rules, "vip", "gpt-4o")
	require.True(t, ok)
	assert.Equal(t, []int{101}, rule.ChannelIDs)
	assert.True(t, rule.Strict)

	// More specific wildcard beats "*"
	rule, ok = ResolveUserChannelPriority(rules, "vip", "gpt-4-turbo")
	require.True(t, ok)
	assert.Equal(t, []int{102}, rule.ChannelIDs)

	// Exact group "*" beats all-groups exact model
	rule, ok = ResolveUserChannelPriority(rules, "vip", "claude-3")
	require.True(t, ok)
	assert.Equal(t, []int{103}, rule.ChannelIDs)

	// Fallback to "*" group when concrete group has no entry
	rule, ok = ResolveUserChannelPriority(rules, "default", "gpt-4o")
	require.True(t, ok)
	assert.Equal(t, []int{201}, rule.ChannelIDs)

	// Empty ChannelIDs entry is ignored and falls back to wildcard
	rule, ok = ResolveUserChannelPriority(rules, "default", "empty")
	require.True(t, ok)
	assert.Equal(t, []int{202}, rule.ChannelIDs)
}
