package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaykitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelSelectAutoGroupsTest(t *testing.T) *gorm.DB {
	t.Helper()

	originalDB := model.DB
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalRetryTimes := common.RetryTimes
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	originalMaxTokenAutoGroups := setting.GetMaxTokenAutoGroups()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	model.DB = db
	common.MemoryCacheEnabled = true
	common.RetryTimes = 0

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":2}`))
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))

	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.RetryTimes = originalRetryTimes
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMaxTokenAutoGroups)))

		if originalMemoryCacheEnabled && originalDB != nil &&
			originalDB.Migrator().HasTable(&model.Channel{}) && originalDB.Migrator().HasTable(&model.Ability{}) {
			model.InitChannelCache()
		}
		sqlDB, err := db.DB()
		if err == nil {
			require.NoError(t, sqlDB.Close())
		}
	})

	return db
}

func createChannelSelectAutoGroupsChannel(t *testing.T, db *gorm.DB, id int, group, modelName string) {
	t.Helper()
	priority := int64(0)
	weight := uint(100)
	require.NoError(t, db.Create(&model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeOpenAI,
		Key:      fmt.Sprintf("key-%d", id),
		Status:   common.ChannelStatusEnabled,
		Name:     fmt.Sprintf("channel-%d", id),
		Weight:   &weight,
		Models:   modelName,
		Group:    group,
		Priority: &priority,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestCacheGetRandomSatisfiedChannelUsesTokenAutoGroupsWhenGlobalAutoIsEmpty(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "auto-groups-runtime-model"
	createChannelSelectAutoGroupsChannel(t, db, 2101, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2102, "default", modelName)
	model.InitChannelCache()

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, true)

	retry := 0
	param := &RetryParam{
		Ctx:         ctx,
		TokenGroup:  "auto",
		ModelName:   modelName,
		RequestPath: "/v1/chat/completions",
		Retry:       &retry,
	}

	first, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, 2101, first.Id)
	assert.Equal(t, "vip", selectedGroup)
	assert.Equal(t, "vip", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
	assert.Empty(t, setting.GetAutoGroups(), "the selection must not depend on the global Auto list")

	param.IncreaseRetry()
	second, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.Equal(t, 2102, second.Id)
	assert.Equal(t, "default", selectedGroup)
	assert.Equal(t, "default", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
}

func TestChannelPriorityOrderingMidRetryDisableAndStrictFallback(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "gpt-4o"
	createChannelSelectAutoGroupsChannel(t, db, 3101, "default", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 3102, "default", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 3103, "default", modelName)
	model.InitChannelCache()

	gin.SetMode(gin.TestMode)

	// 1. Strict mode: ordered selection, mid-retry auto-disable does not skip 3102, never falls back to 3103.
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyUserSetting, relaykitdto.UserSetting{
		ChannelPriorities: map[string]map[string]relaykitdto.UserChannelPriorityRule{
			"default": {
				modelName: {ChannelIDs: []int{3101, 3102}, Strict: true},
			},
		},
	})
	retry := 0
	param := &RetryParam{Ctx: ctx, TokenGroup: "default", ModelName: modelName, Retry: &retry}

	ch, _, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, ch)
	assert.Equal(t, 3101, ch.Id)
	AppendUsedChannel(ctx, ch.Id)

	// Simulate auto-disable of 3101 mid-retry.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 3101).Update("status", common.ChannelStatusAutoDisabled).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 3101).Update("enabled", false).Error)
	model.InitChannelCache()

	param.IncreaseRetry()
	ch, _, err = CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, ch)
	assert.Equal(t, 3102, ch.Id, "mid-retry disable of 3101 must not skip healthy 3102")
	AppendUsedChannel(ctx, ch.Id)

	// Exhausted preferred list with strict=true still cycles eligible preferred channel (never 3103).
	param.IncreaseRetry()
	ch, _, err = CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, ch)
	assert.Equal(t, 3102, ch.Id)

	// Non-strict mode falls back to remaining group channel 3103 after preferred channels are attempted.
	common.SetContextKey(ctx, constant.ContextKeyUserSetting, relaykitdto.UserSetting{
		ChannelPriorities: map[string]map[string]relaykitdto.UserChannelPriorityRule{
			"default": {
				modelName: {ChannelIDs: []int{3101, 3102}, Strict: false},
			},
		},
	})
	ch, _, err = CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, ch)
	assert.Equal(t, 3103, ch.Id)

	// When zero eligible preferred channels remain, strict=true returns (nil, nil) without touching 3103.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 3102).Update("status", common.ChannelStatusAutoDisabled).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 3102).Update("enabled", false).Error)
	model.InitChannelCache()

	common.SetContextKey(ctx, constant.ContextKeyUserSetting, relaykitdto.UserSetting{
		ChannelPriorities: map[string]map[string]relaykitdto.UserChannelPriorityRule{
			"default": {
				modelName: {ChannelIDs: []int{3101, 3102}, Strict: true},
			},
		},
	})
	ch, _, err = CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	assert.Nil(t, ch)
}

func TestSelectChannelForRequestAutoGroupAffinityRespectsChannelPriorities(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "gpt-4o"
	createChannelSelectAutoGroupsChannel(t, db, 3201, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 3202, "vip", modelName)
	model.InitChannelCache()

	rule := operation_setting.ChannelAffinityRule{
		Name:       "auto-priority-affinity-test",
		ModelRegex: []string{"^gpt-4o$"},
		PathRegex:  []string{"/v1/chat/completions"},
		KeySources: []operation_setting.ChannelAffinityKeySource{
			{Type: "request_header", Key: "X-Affinity-Key"},
		},
		IncludeRuleName:  true,
		IncludeModelName: true,
	}
	affinityValue := fmt.Sprintf("auto-prio-%d", time.Now().UnixNano())
	cacheKeySuffix := buildChannelAffinityCacheKeySuffix(rule, modelName, "auto", affinityValue)
	cache := getChannelAffinityCache()
	require.NoError(t, cache.SetWithTTL(cacheKeySuffix, 3202, time.Minute))
	t.Cleanup(func() {
		_, _ = cache.DeleteMany([]string{cacheKeySuffix})
	})

	affinitySetting := operation_setting.GetChannelAffinitySetting()
	origRules := affinitySetting.Rules
	affinitySetting.Rules = append([]operation_setting.ChannelAffinityRule{rule}, origRules...)
	t.Cleanup(func() {
		affinitySetting.Rules = origRules
	})

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Affinity-Key", affinityValue)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	common.SetContextKey(ctx, constant.ContextKeyUserSetting, relaykitdto.UserSetting{
		ChannelPriorities: map[string]map[string]relaykitdto.UserChannelPriorityRule{
			"vip": {
				modelName: {ChannelIDs: []int{3201}, Strict: true},
			},
		},
	})

	retry := 0
	ch, selectGroup, selectErr := SelectChannelForRequest(ctx, modelName, &RetryParam{
		Ctx:         ctx,
		TokenGroup:  "auto",
		ModelName:   modelName,
		RequestPath: "/v1/chat/completions",
		Retry:       &retry,
	})
	require.Nil(t, selectErr)
	require.NotNil(t, ch)
	assert.Equal(t, "vip", selectGroup)
	assert.Equal(t, 3201, ch.Id, "affinity hit on 3202 must not bypass vip ChannelPriorities")
}
