/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
import { useQuery } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { MultiSelect } from '@/components/multi-select'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { api } from '@/lib/api'

export type UserGroupModelRatios = Record<string, Record<string, number>>

type GroupModelsResponse = {
  success: boolean
  data?: {
    group_models?: Record<string, string[]>
    all_models?: string[]
  }
}

type UserModelRatiosSectionProps = {
  userGroup?: string
  groupOptions: string[]
  value: UserGroupModelRatios
  onChange: (next: UserGroupModelRatios) => void
}

const ALL_GROUPS_KEY = '*'

export function parseUserGroupModelRatios(
  setting?: string
): UserGroupModelRatios {
  if (!setting) return {}
  try {
    const parsed = JSON.parse(setting) as {
      group_model_ratios?: Record<string, unknown>
      model_ratios?: Record<string, unknown>
    }
    const result: UserGroupModelRatios = {}

    if (
      parsed?.group_model_ratios &&
      typeof parsed.group_model_ratios === 'object' &&
      !Array.isArray(parsed.group_model_ratios)
    ) {
      for (const [group, rawModels] of Object.entries(
        parsed.group_model_ratios
      )) {
        if (
          !group.trim() ||
          !rawModels ||
          typeof rawModels !== 'object' ||
          Array.isArray(rawModels)
        ) {
          continue
        }
        const inner: Record<string, number> = {}
        for (const [pattern, rawRatio] of Object.entries(
          rawModels as Record<string, unknown>
        )) {
          if (
            pattern.trim() &&
            typeof rawRatio === 'number' &&
            Number.isFinite(rawRatio) &&
            rawRatio >= 0
          ) {
            inner[pattern] = rawRatio
          }
        }
        if (Object.keys(inner).length > 0) {
          result[group] = inner
        }
      }
    }

    // Backwards compatibility with legacy flat model_ratios (treated as all groups "*")
    if (
      parsed?.model_ratios &&
      typeof parsed.model_ratios === 'object' &&
      !Array.isArray(parsed.model_ratios)
    ) {
      const legacyInner: Record<string, number> = {
        ...(result[ALL_GROUPS_KEY] ?? {}),
      }
      for (const [pattern, rawRatio] of Object.entries(parsed.model_ratios)) {
        if (
          pattern.trim() &&
          typeof rawRatio === 'number' &&
          Number.isFinite(rawRatio) &&
          rawRatio >= 0 &&
          !(pattern in legacyInner)
        ) {
          legacyInner[pattern] = rawRatio
        }
      }
      if (Object.keys(legacyInner).length > 0) {
        result[ALL_GROUPS_KEY] = legacyInner
      }
    }

    return result
  } catch {
    return {}
  }
}

export function UserModelRatiosSection(props: UserModelRatiosSectionProps) {
  const { t } = useTranslation()
  const [selectedGroup, setSelectedGroup] = useState<string>(
    props.userGroup || props.groupOptions[0] || ALL_GROUPS_KEY
  )
  const [selectedPatterns, setSelectedPatterns] = useState<string[]>([])
  const [ratioInput, setRatioInput] = useState('')
  const [ratioDrafts, setRatioDrafts] = useState<Record<string, string>>({})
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

  const handleAdd = useCallback(() => {
    const group = selectedGroup.trim() || ALL_GROUPS_KEY
    const patterns = selectedPatterns
      .map((item) => item.trim())
      .filter(Boolean)
    const parsed = Number(ratioInput)
    if (patterns.length === 0) {
      setErrorMsg(t('Model pattern cannot be empty'))
      return
    }
    if (ratioInput.trim() === '' || !Number.isFinite(parsed) || parsed < 0) {
      setErrorMsg(t('Please enter a non-negative ratio'))
      return
    }
    const nextGroupModels: Record<string, number> = {
      ...(props.value[group] ?? {}),
    }
    for (const pattern of patterns) {
      nextGroupModels[pattern] = parsed
    }
    props.onChange({
      ...props.value,
      [group]: nextGroupModels,
    })
    setSelectedPatterns([])
    setRatioInput('')
    setErrorMsg(null)
  }, [selectedGroup, selectedPatterns, ratioInput, props, t])

  const handleUpdateRatio = useCallback(
    (group: string, pattern: string, nextValue: string) => {
      if (nextValue.trim() === '') return
      const parsed = Number(nextValue)
      if (!Number.isFinite(parsed) || parsed < 0) return
      props.onChange({
        ...props.value,
        [group]: { ...(props.value[group] ?? {}), [pattern]: parsed },
      })
    },
    [props]
  )

  const handleDelete = useCallback(
    (group: string, pattern: string) => {
      const next: UserGroupModelRatios = { ...props.value }
      const models = { ...(next[group] ?? {}) }
      delete models[pattern]
      if (Object.keys(models).length === 0) {
        delete next[group]
      } else {
        next[group] = models
      }
      setRatioDrafts((prev) => {
        const key = `${group}::${pattern}`
        if (!(key in prev)) return prev
        const updated = { ...prev }
        delete updated[key]
        return updated
      })
      props.onChange(next)
    },
    [props]
  )

  const flatRows = useMemo(() => {
    const rows: Array<{ group: string; pattern: string; ratio: number }> = []
    for (const [group, models] of Object.entries(props.value)) {
      for (const [pattern, ratio] of Object.entries(models)) {
        rows.push({ group, pattern, ratio })
      }
    }
    return rows
  }, [props.value])

  return (
    <div className='flex flex-col gap-4'>
      <div className='flex flex-col gap-1'>
        <h3 className='text-sm font-medium'>
          {t('User model ratio overrides')}
        </h3>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Root only. Overrides the ratio for this user on a specific group and model (or wildcard like gemini*). Choose All groups (*) to apply across every group.'
          )}
        </p>
      </div>

      <div className='flex flex-col gap-3 rounded-lg border bg-muted/20 p-4'>
        <div className='grid grid-cols-1 gap-3 sm:grid-cols-2'>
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
            <Label className='text-xs'>{t('Ratio')}</Label>
            <Input
              type='number'
              min={0}
              step='any'
              value={ratioInput}
              onChange={(e) => setRatioInput(e.target.value)}
              placeholder='0.45'
            />
          </div>
        </div>

        <div className='grid grid-cols-1 items-end gap-3 sm:grid-cols-[minmax(0,1fr)_auto]'>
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
          <Button type='button' size='sm' onClick={handleAdd}>
            <Plus className='size-4' aria-hidden='true' />
            {t('Add')}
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
          title={t('No user-specific model ratio overrides configured.')}
        />
      ) : (
        <div className='flex flex-col gap-2.5'>
          {flatRows.map(({ group, pattern, ratio }) => {
            const rowKey = `${group}::${pattern}`
            return (
              <div
                key={rowKey}
                className='flex flex-wrap items-center justify-between gap-2 rounded-lg border bg-card px-3 py-2.5'
              >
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
                <div className='flex shrink-0 items-center gap-1.5'>
                  <Input
                    type='number'
                    min={0}
                    step='any'
                    className='h-8 w-24 text-xs'
                    aria-label={t('Ratio')}
                    value={ratioDrafts[rowKey] ?? String(ratio)}
                    onChange={(e) => {
                      const nextValue = e.target.value
                      setRatioDrafts((prev) => ({
                        ...prev,
                        [rowKey]: nextValue,
                      }))
                      handleUpdateRatio(group, pattern, nextValue)
                    }}
                    onBlur={() => {
                      setRatioDrafts((prev) => {
                        if (!(rowKey in prev)) return prev
                        const updated = { ...prev }
                        delete updated[rowKey]
                        return updated
                      })
                    }}
                  />
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon'
                    className='size-7'
                    onClick={() => handleDelete(group, pattern)}
                    aria-label={t('Delete')}
                  >
                    <Trash2
                      className='size-3.5 text-destructive'
                      aria-hidden='true'
                    />
                  </Button>
                </div>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
