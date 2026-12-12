/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
import { useQuery } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, ChevronRight, Plus, Trash2, X } from 'lucide-react'
import { Fragment, useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { MultiSelect } from '@/components/multi-select'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { api } from '@/lib/api'

export type UserChannelPriorityRule = {
  channel_ids: number[]
  strict?: boolean
}

export type UserChannelPriorities = Record<
  string,
  Record<string, UserChannelPriorityRule>
>

type ChannelSummary = {
  id: number
  name: string
  groups: string[]
  tag?: string
  priority: number
  status: number
}

type GroupModelsResponse = {
  success: boolean
  data?: {
    group_models?: Record<string, string[]>
    all_models?: string[]
    channels?: ChannelSummary[]
  }
}

type UserChannelPrioritiesSectionProps = {
  userGroup?: string
  groupOptions: string[]
  value: UserChannelPriorities
  onChange: (next: UserChannelPriorities) => void
}

const ALL_GROUPS_KEY = '*'

export function parseUserChannelPriorities(
  setting?: string
): UserChannelPriorities {
  if (!setting) return {}
  try {
    const parsed = JSON.parse(setting) as {
      channel_priorities?: Record<string, unknown>
    }
    if (
      !parsed?.channel_priorities ||
      typeof parsed.channel_priorities !== 'object' ||
      Array.isArray(parsed.channel_priorities)
    ) {
      return {}
    }
    const result: UserChannelPriorities = {}
    for (const [group, rawModels] of Object.entries(
      parsed.channel_priorities
    )) {
      if (
        !group.trim() ||
        !rawModels ||
        typeof rawModels !== 'object' ||
        Array.isArray(rawModels)
      ) {
        continue
      }
      const inner: Record<string, UserChannelPriorityRule> = {}
      for (const [pattern, rawRule] of Object.entries(
        rawModels as Record<string, unknown>
      )) {
        if (!pattern.trim() || !rawRule || typeof rawRule !== 'object') {
          continue
        }
        const ruleObj = rawRule as {
          channel_ids?: unknown
          strict?: unknown
        }
        if (!Array.isArray(ruleObj.channel_ids)) continue
        const ids = ruleObj.channel_ids
          .map((id) => Number(id))
          .filter((id) => Number.isInteger(id) && id > 0)
        if (ids.length > 0) {
          inner[pattern] = {
            channel_ids: Array.from(new Set(ids)),
            strict: Boolean(ruleObj.strict),
          }
        }
      }
      if (Object.keys(inner).length > 0) {
        result[group] = inner
      }
    }
    return result
  } catch {
    return {}
  }
}

export function UserChannelPrioritiesSection(
  props: UserChannelPrioritiesSectionProps
) {
  const { t } = useTranslation()
  const [selectedGroup, setSelectedGroup] = useState<string>(
    props.userGroup || props.groupOptions[0] || ALL_GROUPS_KEY
  )
  const [selectedPatterns, setSelectedPatterns] = useState<string[]>([])
  const [orderedChannelIDs, setOrderedChannelIDs] = useState<number[]>([])
  const [channelPickerValue, setChannelPickerValue] = useState<string>('')
  const [strictMode, setStrictMode] = useState(false)
  const [errorMsg, setErrorMsg] = useState<string | null>(null)

  useEffect(() => {
    if (props.userGroup) {
      setSelectedGroup(props.userGroup)
    }
  }, [props.userGroup])

  const { data: groupModelsData } = useQuery({
    queryKey: ['option-group-models'],
    queryFn: async () => {
      const res = await api.get<GroupModelsResponse>('/api/option/group_models')
      return res.data?.data
    },
    staleTime: 2 * 60 * 1000,
  })

  const availableGroups = useMemo(() => {
    const set = new Set<string>(props.groupOptions)
    if (props.userGroup) set.add(props.userGroup)
    for (const g of Object.keys(props.value)) {
      if (g !== ALL_GROUPS_KEY) set.add(g)
    }
    return Array.from(set)
  }, [props.groupOptions, props.userGroup, props.value])

  const modelOptions = useMemo(() => {
    const byGroup = groupModelsData?.group_models ?? {}
    if (selectedGroup === ALL_GROUPS_KEY) {
      return (groupModelsData?.all_models ?? []).map((name) => ({
        value: name,
        label: name,
      }))
    }
    const groupSpecific = byGroup[selectedGroup] ?? []
    const allTag = byGroup.all ?? []
    const combined =
      groupSpecific.length > 0 || allTag.length > 0
        ? Array.from(new Set([...groupSpecific, ...allTag]))
        : (groupModelsData?.all_models ?? [])
    return combined.map((name) => ({ value: name, label: name }))
  }, [groupModelsData, selectedGroup])

  const allChannels = useMemo(
    () => groupModelsData?.channels ?? [],
    [groupModelsData]
  )

  const channelByID = useMemo(() => {
    const map = new Map<number, ChannelSummary>()
    for (const ch of allChannels) {
      map.set(ch.id, ch)
    }
    return map
  }, [allChannels])

  const selectableChannels = useMemo(() => {
    const selectedSet = new Set(orderedChannelIDs)
    const filtered = allChannels.filter((ch) => {
      if (selectedSet.has(ch.id)) return false
      if (selectedGroup === ALL_GROUPS_KEY) return true
      return ch.groups.includes(selectedGroup)
    })
    return filtered.length > 0
      ? filtered
      : allChannels.filter((ch) => !selectedSet.has(ch.id))
  }, [allChannels, orderedChannelIDs, selectedGroup])

  const formatChannelLabel = useCallback(
    (id: number) => {
      const ch = channelByID.get(id)
      if (!ch) return `#${id}`
      return `#${ch.id} ${ch.name}`
    },
    [channelByID]
  )

  const handlePickChannel = useCallback((rawId: string | null) => {
    if (!rawId) return
    const id = Number(rawId)
    if (!Number.isInteger(id) || id <= 0) return
    setOrderedChannelIDs((prev) => (prev.includes(id) ? prev : [...prev, id]))
    setChannelPickerValue('')
  }, [])

  const handleMoveChannel = useCallback((index: number, delta: -1 | 1) => {
    setOrderedChannelIDs((prev) => {
      const target = index + delta
      if (target < 0 || target >= prev.length) return prev
      const next = [...prev]
      const current = next[index]
      next[index] = next[target]
      next[target] = current
      return next
    })
  }, [])

  const handleRemovePickedChannel = useCallback((id: number) => {
    setOrderedChannelIDs((prev) => prev.filter((item) => item !== id))
  }, [])

  const handleAddRule = useCallback(() => {
    const group = selectedGroup.trim() || ALL_GROUPS_KEY
    const patterns = selectedPatterns
      .map((item) => item.trim())
      .filter(Boolean)
    if (patterns.length === 0) {
      setErrorMsg(t('Model pattern cannot be empty'))
      return
    }
    if (orderedChannelIDs.length === 0) {
      setErrorMsg(t('Please select at least one channel'))
      return
    }
    const nextGroupRules: Record<string, UserChannelPriorityRule> = {
      ...(props.value[group] ?? {}),
    }
    for (const pattern of patterns) {
      nextGroupRules[pattern] = {
        channel_ids: [...orderedChannelIDs],
        strict: strictMode,
      }
    }
    props.onChange({
      ...props.value,
      [group]: nextGroupRules,
    })
    setSelectedPatterns([])
    setOrderedChannelIDs([])
    setStrictMode(false)
    setErrorMsg(null)
  }, [
    selectedGroup,
    selectedPatterns,
    orderedChannelIDs,
    strictMode,
    props,
    t,
  ])

  const handleToggleStrict = useCallback(
    (group: string, pattern: string, checked: boolean) => {
      const existing = props.value[group]?.[pattern]
      if (!existing) return
      props.onChange({
        ...props.value,
        [group]: {
          ...(props.value[group] ?? {}),
          [pattern]: { ...existing, strict: checked },
        },
      })
    },
    [props]
  )

  const handleDeleteRule = useCallback(
    (group: string, pattern: string) => {
      const next: UserChannelPriorities = { ...props.value }
      const models = { ...(next[group] ?? {}) }
      delete models[pattern]
      if (Object.keys(models).length === 0) {
        delete next[group]
      } else {
        next[group] = models
      }
      props.onChange(next)
    },
    [props]
  )

  const flatRows = useMemo(() => {
    const rows: Array<{
      group: string
      pattern: string
      rule: UserChannelPriorityRule
    }> = []
    for (const [group, models] of Object.entries(props.value)) {
      for (const [pattern, rule] of Object.entries(models)) {
        rows.push({ group, pattern, rule })
      }
    }
    return rows
  }, [props.value])

  return (
    <div className='flex flex-col gap-4'>
      <div className='flex flex-col gap-1'>
        <h3 className='text-sm font-medium'>
          {t('User channel priority overrides')}
        </h3>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Root only. Set the preferred channel order for this user on matching group and model/wildcard rules. Billing still follows the group/user ratio.'
          )}
        </p>
      </div>

      <div className='flex flex-col gap-3 rounded-lg border bg-muted/20 p-4'>
        <div className='grid grid-cols-1 gap-3 sm:grid-cols-[minmax(0,11rem)_minmax(0,1fr)]'>
          <div className='flex flex-col gap-1.5'>
            <Label className='text-xs'>{t('Group')}</Label>
            <Select
              value={selectedGroup}
              onValueChange={(val) => {
                if (val) setSelectedGroup(val)
              }}
            >
              <SelectTrigger className='w-full'>
                <SelectValue placeholder={t('Select group')} />
              </SelectTrigger>
              <SelectContent>
                {availableGroups.map((group) => (
                  <SelectItem key={group} value={group}>
                    {group}
                  </SelectItem>
                ))}
                <SelectItem value={ALL_GROUPS_KEY}>
                  {t('All groups (*)')}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>

          <div className='flex flex-col gap-1.5'>
            <Label className='text-xs'>{t('Model or wildcard pattern')}</Label>
            <MultiSelect
              options={modelOptions}
              selected={selectedPatterns}
              onChange={setSelectedPatterns}
              placeholder='gemini* / gpt-4o'
              allowCreate
              maxVisibleChips={3}
            />
          </div>
        </div>

        <div className='flex flex-col gap-1.5'>
          <Label className='text-xs'>{t('Preferred channels (in order)')}</Label>
          <Select
            value={channelPickerValue}
            onValueChange={handlePickChannel}
          >
            <SelectTrigger className='w-full'>
              <SelectValue placeholder={t('Add channel to priority list')} />
            </SelectTrigger>
            <SelectContent>
              {selectableChannels.map((ch) => (
                <SelectItem key={ch.id} value={String(ch.id)}>
                  {`#${ch.id} ${ch.name}${ch.tag ? ` [${ch.tag}]` : ''}`}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          {orderedChannelIDs.length > 0 ? (
            <div className='flex flex-col gap-1.5 rounded-md border bg-background p-2.5'>
              {orderedChannelIDs.map((chId, index) => (
                <div
                  key={chId}
                  className='flex items-center justify-between gap-2 rounded px-1.5 py-1 text-xs hover:bg-muted/40'
                >
                  <div className='flex min-w-0 items-center gap-2'>
                    <span className='bg-muted text-muted-foreground inline-flex size-5 shrink-0 items-center justify-center rounded-full text-[11px] font-medium tabular-nums'>
                      {index + 1}
                    </span>
                    <span className='truncate font-medium'>
                      {formatChannelLabel(chId)}
                    </span>
                  </div>
                  <div className='flex shrink-0 items-center gap-0.5'>
                    <Button
                      type='button'
                      variant='ghost'
                      size='icon'
                      className='size-6'
                      disabled={index === 0}
                      onClick={() => handleMoveChannel(index, -1)}
                      aria-label={t('Move up')}
                    >
                      <ArrowUp className='size-3.5' aria-hidden='true' />
                    </Button>
                    <Button
                      type='button'
                      variant='ghost'
                      size='icon'
                      className='size-6'
                      disabled={index === orderedChannelIDs.length - 1}
                      onClick={() => handleMoveChannel(index, 1)}
                      aria-label={t('Move down')}
                    >
                      <ArrowDown className='size-3.5' aria-hidden='true' />
                    </Button>
                    <Button
                      type='button'
                      variant='ghost'
                      size='icon'
                      className='size-6'
                      onClick={() => handleRemovePickedChannel(chId)}
                      aria-label={t('Delete')}
                    >
                      <X
                        className='size-3.5 text-destructive'
                        aria-hidden='true'
                      />
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          ) : null}
        </div>

        <div className='flex flex-wrap items-center justify-between gap-3 pt-1'>
          <div className='flex items-center gap-2'>
            <Switch
              checked={strictMode}
              onCheckedChange={setStrictMode}
              id='channel-priority-strict'
            />
            <Label
              htmlFor='channel-priority-strict'
              className='text-xs font-normal'
            >
              {t('Strict mode (no fallback to other channels)')}
            </Label>
          </div>
          <Button
            type='button'
            size='sm'
            onClick={handleAddRule}
          >
            <Plus className='size-4' aria-hidden='true' />
            {t('Add rule')}
          </Button>
        </div>

        {errorMsg ? (
          <p className='text-destructive text-xs'>{errorMsg}</p>
        ) : null}
      </div>

      {flatRows.length === 0 ? (
        <EmptyState
          bordered
          className='min-h-32 py-6'
          title={t('No user-specific channel priority overrides configured.')}
        />
      ) : (
        <div className='flex flex-col gap-2.5'>
          {flatRows.map(({ group, pattern, rule }) => (
            <div
              key={`${group}::${pattern}`}
              className='flex flex-col gap-2.5 rounded-lg border bg-card p-3'
            >
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
                  <StatusBadge
                    variant={group === ALL_GROUPS_KEY ? 'warning' : 'neutral'}
                  >
                    {group === ALL_GROUPS_KEY ? t('All groups (*)') : group}
                  </StatusBadge>
                  <code className='rounded bg-muted px-2 py-0.5 font-mono text-xs font-medium'>
                    {pattern}
                  </code>
                  {pattern.includes('*') ? (
                    <StatusBadge variant='info'>{t('Wildcard')}</StatusBadge>
                  ) : null}
                </div>
                <div className='flex shrink-0 items-center gap-2'>
                  <div className='flex items-center gap-1.5'>
                    <Switch
                      checked={Boolean(rule.strict)}
                      onCheckedChange={(checked) =>
                        handleToggleStrict(group, pattern, checked)
                      }
                      aria-label={
                        rule.strict
                          ? t('Strict: selected channels only')
                          : t('Fallback: allow other channels in group')
                      }
                    />
                    <span className='text-muted-foreground text-xs'>
                      {rule.strict
                        ? t('Strict: selected channels only')
                        : t('Fallback: allow other channels in group')}
                    </span>
                  </div>
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon'
                    className='size-7 shrink-0'
                    onClick={() => handleDeleteRule(group, pattern)}
                    aria-label={t('Delete')}
                  >
                    <Trash2
                      className='size-3.5 text-destructive'
                      aria-hidden='true'
                    />
                  </Button>
                </div>
              </div>

              <div className='flex flex-wrap items-center gap-1.5'>
                {rule.channel_ids.map((chId, index) => (
                  <Fragment key={chId}>
                    {index > 0 ? (
                      <ChevronRight
                        className='size-3.5 shrink-0 text-muted-foreground/70'
                        aria-hidden='true'
                      />
                    ) : null}
                    <span className='inline-flex items-center gap-1.5 rounded-full border bg-muted/40 px-2.5 py-0.5 text-xs'>
                      <span className='bg-background text-muted-foreground inline-flex size-4 shrink-0 items-center justify-center rounded-full border text-[10px] font-semibold tabular-nums'>
                        {index + 1}
                      </span>
                      <span className='font-medium'>
                        {formatChannelLabel(chId)}
                      </span>
                    </span>
                  </Fragment>
                ))}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
