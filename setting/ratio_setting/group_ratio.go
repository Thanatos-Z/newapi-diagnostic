package ratio_setting

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/types"
)

var defaultGroupRatio = map[string]float64{
	"default": 1,
	"vip":     1,
	"svip":    1,
}

var groupRatioMap = types.NewRWMap[string, float64]()

var defaultGroupGroupRatio = map[string]map[string]float64{
	"vip": {
		"edit_this": 0.9,
	},
}

var groupGroupRatioMap = types.NewRWMap[string, map[string]float64]()

var defaultGroupModelRatio = map[string]map[string]float64{}

var groupModelRatioMap = types.NewRWMap[string, map[string]float64]()

var defaultGroupSpecialUsableGroup = map[string]map[string]string{}

type GroupRatioSetting struct {
	GroupRatio              *types.RWMap[string, float64]            `json:"group_ratio"`
	GroupGroupRatio         *types.RWMap[string, map[string]float64] `json:"group_group_ratio"`
	GroupModelRatio         *types.RWMap[string, map[string]float64] `json:"group_model_ratio"`
	GroupSpecialUsableGroup *types.RWMap[string, map[string]string]  `json:"group_special_usable_group"`
}

var groupRatioSetting GroupRatioSetting

func init() {
	groupSpecialUsableGroup := types.NewRWMap[string, map[string]string]()
	groupSpecialUsableGroup.AddAll(defaultGroupSpecialUsableGroup)

	groupRatioMap.AddAll(defaultGroupRatio)
	groupGroupRatioMap.AddAll(defaultGroupGroupRatio)
	groupModelRatioMap.AddAll(defaultGroupModelRatio)

	groupRatioSetting = GroupRatioSetting{
		GroupSpecialUsableGroup: groupSpecialUsableGroup,
		GroupRatio:              groupRatioMap,
		GroupGroupRatio:         groupGroupRatioMap,
		GroupModelRatio:         groupModelRatioMap,
	}

	config.GlobalConfig.Register("group_ratio_setting", &groupRatioSetting)
}

func GetGroupRatioSetting() *GroupRatioSetting {
	if groupRatioSetting.GroupSpecialUsableGroup == nil {
		groupRatioSetting.GroupSpecialUsableGroup = types.NewRWMap[string, map[string]string]()
		groupRatioSetting.GroupSpecialUsableGroup.AddAll(defaultGroupSpecialUsableGroup)
	}
	return &groupRatioSetting
}

func GetGroupRatioCopy() map[string]float64 {
	return groupRatioMap.ReadAll()
}

func ContainsGroupRatio(name string) bool {
	_, ok := groupRatioMap.Get(name)
	return ok
}

func GroupRatio2JSONString() string {
	return groupRatioMap.MarshalJSONString()
}

func UpdateGroupRatioByJSONString(jsonStr string) error {
	return types.LoadFromJsonString(groupRatioMap, jsonStr)
}

func GetGroupRatio(name string) float64 {
	ratio, ok := groupRatioMap.Get(name)
	if !ok {
		common.SysLog(common.LogText("group ratio not found: %s", name))
		return 1
	}
	return ratio
}

func GetGroupGroupRatio(userGroup, usingGroup string) (float64, bool) {
	gp, ok := groupGroupRatioMap.Get(userGroup)
	if !ok {
		return -1, false
	}
	ratio, ok := gp[usingGroup]
	if !ok {
		return -1, false
	}
	return ratio, true
}

func GroupGroupRatio2JSONString() string {
	return groupGroupRatioMap.MarshalJSONString()
}

func UpdateGroupGroupRatioByJSONString(jsonStr string) error {
	return types.LoadFromJsonString(groupGroupRatioMap, jsonStr)
}

func CheckGroupRatio(jsonStr string) error {
	checkGroupRatio := make(map[string]float64)
	err := common.Unmarshal([]byte(jsonStr), &checkGroupRatio)
	if err != nil {
		return err
	}
	for name, ratio := range checkGroupRatio {
		if !isValidOverrideRatio(ratio) {
			return errors.New("group ratio must be a non-negative finite number: " + name)
		}
	}
	return nil
}

func GetGroupModelRatioMapCopy() map[string]map[string]float64 {
	raw := groupModelRatioMap.ReadAll()
	copied := make(map[string]map[string]float64, len(raw))
	for group, models := range raw {
		inner := make(map[string]float64, len(models))
		for pattern, ratio := range models {
			inner[pattern] = ratio
		}
		copied[group] = inner
	}
	return copied
}

func GetGroupModelRatio(usingGroup, modelName string) (float64, bool) {
	if usingGroup == "" || modelName == "" {
		return -1, false
	}
	models, ok := groupModelRatioMap.Get(usingGroup)
	if !ok || len(models) == 0 {
		return -1, false
	}
	return MatchModelRatioPattern(models, modelName)
}

func GroupModelRatio2JSONString() string {
	return groupModelRatioMap.MarshalJSONString()
}

func UpdateGroupModelRatioByJSONString(jsonStr string) error {
	if err := CheckGroupModelRatio(jsonStr); err != nil {
		return err
	}
	return types.LoadFromJsonString(groupModelRatioMap, jsonStr)
}

func ValidateModelRatioMap(ratios map[string]float64) error {
	for pattern, ratio := range ratios {
		if strings.TrimSpace(pattern) == "" {
			return errors.New("model pattern cannot be empty")
		}
		if !isValidOverrideRatio(ratio) {
			return fmt.Errorf("model ratio must be a non-negative finite number: %s", pattern)
		}
	}
	return nil
}

func ValidateGroupModelRatioMap(groupModels map[string]map[string]float64) error {
	for group, models := range groupModels {
		if strings.TrimSpace(group) == "" {
			return errors.New("group name cannot be empty")
		}
		if err := ValidateModelRatioMap(models); err != nil {
			return fmt.Errorf("group %s: %w", group, err)
		}
	}
	return nil
}

func CheckGroupModelRatio(jsonStr string) error {
	checkMap := make(map[string]map[string]float64)
	if err := common.Unmarshal([]byte(jsonStr), &checkMap); err != nil {
		return err
	}
	return ValidateGroupModelRatioMap(checkMap)
}

// MatchModelRatioPattern matches modelName against a pattern->ratio map.
// Exact matches win first; otherwise the most specific '*' wildcard match wins.
func MatchModelRatioPattern(ratios map[string]float64, modelName string) (float64, bool) {
	ratio, ok := matchModelPatternAny(ratios, isValidOverrideRatio, modelName)
	if !ok {
		return -1, false
	}
	return ratio, true
}

// ResolveEffectiveGroupRatio resolves the effective group ratio with precedence:
// 1. User x UsingGroup x Model override
// 2. User x All-groups ("*") x Model override (including legacy userModelRatios)
// 3. UsingGroup x Model override
// 4. UserGroup x UsingGroup special ratio (group_group_ratio)
// 5. UsingGroup default ratio (group_ratio)
func ResolveEffectiveGroupRatio(
	userGroupModelRatios map[string]map[string]float64,
	legacyUserModelRatios map[string]float64,
	userGroup, usingGroup string,
	modelNames ...string,
) (float64, string, bool) {
	if usingGroup != "" && len(userGroupModelRatios) > 0 {
		if models := userGroupModelRatios[usingGroup]; len(models) > 0 {
			if ratio, ok := matchModelPatternAny(models, isValidOverrideRatio, modelNames...); ok {
				return ratio, "user_group_model", true
			}
		}
	}
	if len(userGroupModelRatios) > 0 {
		if allGroupModels := userGroupModelRatios["*"]; len(allGroupModels) > 0 {
			if ratio, ok := matchModelPatternAny(allGroupModels, isValidOverrideRatio, modelNames...); ok {
				return ratio, "user_model", true
			}
		}
	}
	if len(legacyUserModelRatios) > 0 {
		if ratio, ok := matchModelPatternAny(legacyUserModelRatios, isValidOverrideRatio, modelNames...); ok {
			return ratio, "user_model", true
		}
	}
	if usingGroup != "" {
		if models, ok := groupModelRatioMap.Get(usingGroup); ok && len(models) > 0 {
			if ratio, ok := matchModelPatternAny(models, isValidOverrideRatio, modelNames...); ok {
				return ratio, "group_model", true
			}
		}
	}
	if ratio, ok := GetGroupGroupRatio(userGroup, usingGroup); ok {
		return ratio, "group_group", true
	}
	return GetGroupRatio(usingGroup), "group", false
}

func isValidOverrideRatio(ratio float64) bool {
	return !math.IsNaN(ratio) && !math.IsInf(ratio, 0) && ratio >= 0
}

func wildcardMatch(pattern, text string) bool {
	pIdx, tIdx := 0, 0
	starIdx, matchIdx := -1, 0
	for tIdx < len(text) {
		if pIdx < len(pattern) && pattern[pIdx] == text[tIdx] {
			pIdx++
			tIdx++
		} else if pIdx < len(pattern) && pattern[pIdx] == '*' {
			starIdx = pIdx
			matchIdx = tIdx
			pIdx++
		} else if starIdx != -1 {
			pIdx = starIdx + 1
			matchIdx++
			tIdx = matchIdx
		} else {
			return false
		}
	}
	for pIdx < len(pattern) && pattern[pIdx] == '*' {
		pIdx++
	}
	return pIdx == len(pattern)
}

func matchModelPatternAny[T any](patterns map[string]T, valid func(T) bool, modelNames ...string) (T, bool) {
	var zero T
	if len(patterns) == 0 || len(modelNames) == 0 {
		return zero, false
	}
	// Check exact matches across all candidate model names before wildcards.
	for _, modelName := range modelNames {
		if modelName == "" {
			continue
		}
		if val, ok := patterns[modelName]; ok && (valid == nil || valid(val)) {
			return val, true
		}
	}

	for _, modelName := range modelNames {
		if modelName == "" {
			continue
		}
		matched := false
		var bestVal T
		bestLiteralLen := -1
		bestPatternLen := -1
		bestPattern := ""

		for pattern, val := range patterns {
			if !strings.Contains(pattern, "*") || (valid != nil && !valid(val)) {
				continue
			}
			if !wildcardMatch(pattern, modelName) {
				continue
			}
			literalLen := len(pattern) - strings.Count(pattern, "*")
			better := !matched ||
				literalLen > bestLiteralLen ||
				(literalLen == bestLiteralLen && len(pattern) > bestPatternLen) ||
				(literalLen == bestLiteralLen && len(pattern) == bestPatternLen && pattern < bestPattern)
			if better {
				matched = true
				bestVal = val
				bestLiteralLen = literalLen
				bestPatternLen = len(pattern)
				bestPattern = pattern
			}
		}
		if matched {
			return bestVal, true
		}
	}
	return zero, false
}

// ResolveUserChannelPriority resolves a user's channel priority rule for (usingGroup, modelNames...).
// Exact group beats "*" all-groups; within a group, exact model beats most-specific '*' wildcard.
func ResolveUserChannelPriority(
	rules map[string]map[string]dto.UserChannelPriorityRule,
	usingGroup string,
	modelNames ...string,
) (dto.UserChannelPriorityRule, bool) {
	if len(rules) == 0 {
		return dto.UserChannelPriorityRule{}, false
	}
	isValidRule := func(r dto.UserChannelPriorityRule) bool {
		return len(r.ChannelIDs) > 0
	}
	if usingGroup != "" {
		if groupRules := rules[usingGroup]; len(groupRules) > 0 {
			if rule, ok := matchModelPatternAny(groupRules, isValidRule, modelNames...); ok {
				return rule, true
			}
		}
	}
	if allRules := rules["*"]; len(allRules) > 0 {
		if rule, ok := matchModelPatternAny(allRules, isValidRule, modelNames...); ok {
			return rule, true
		}
	}
	return dto.UserChannelPriorityRule{}, false
}

func ValidateUserChannelPriorities(rules map[string]map[string]dto.UserChannelPriorityRule) error {
	for group, modelRules := range rules {
		if strings.TrimSpace(group) == "" {
			return errors.New("group name cannot be empty")
		}
		for pattern, rule := range modelRules {
			if strings.TrimSpace(pattern) == "" {
				return errors.New("model pattern cannot be empty")
			}
			if len(rule.ChannelIDs) == 0 {
				return fmt.Errorf("channel list cannot be empty for %s/%s", group, pattern)
			}
			for _, chID := range rule.ChannelIDs {
				if chID <= 0 {
					return fmt.Errorf("invalid channel id %d for %s/%s", chID, group, pattern)
				}
			}
		}
	}
	return nil
}
