/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
import { useQuery } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { useCallback, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { MultiSelect } from '@/components/multi-select'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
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
import { safeJsonParse } from '../utils/json-parser'

type GroupModelsResponse = {
  success: boolean
  data?: {
    group_models?: Record<string, string[]>
    all_models?: string[]
  }
}

type GroupModelRatioMap = Record<string, Record<string, number>>

type GroupModelRatioEditorProps = {
  groupOptions: string[]
  value: string
  onChange: (value: string) => void
}

function parseGroupModelRatioMap(value: string): GroupModelRatioMap {
  const parsed = safeJsonParse<Record<string, unknown>>(value, {
    fallback: {},
    silent: true,
  })
  const result: GroupModelRatioMap = {}
  for (const [group, rawModels] of Object.entries(parsed)) {
    if (!rawModels || typeof rawModels !== 'object' || Array.isArray(rawModels)) {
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
  return result
}

export function GroupModelRatioEditor(props: GroupModelRatioEditorProps) {
  const { t } = useTranslation()
  const [selectedGroup, setSelectedGroup] = useState<string>(
    props.groupOptions[0] ?? 'default'
  )
  const [selectedPatterns, setSelectedPatterns] = useState<string[]>([])
  const [ratioInput, setRatioInput] = useState('')
  const [ratioDrafts, setRatioDrafts] = useState<Record<string, string>>({})
  const [errorMsg, setErrorMsg] = useState<string | null>(null)

  const { data: groupModelsData } = useQuery({
    queryKey: ['option-group-models'],
    queryFn: async () => {
      const res = await api.get<GroupModelsResponse>('/api/option/group_models')
      return res.data?.data
    },
    staleTime: 2 * 60 * 1000,
  })

  const modelOptions = useMemo(() => {
    const byGroup = groupModelsData?.group_models ?? {}
    const groupSpecific = byGroup[selectedGroup] ?? []
    const allTag = byGroup.all ?? []
    const combined =
      groupSpecific.length > 0 || allTag.length > 0
        ? Array.from(new Set([...groupSpecific, ...allTag]))
        : (groupModelsData?.all_models ?? [])
    return combined.map((name) => ({ value: name, label: name }))
  }, [groupModelsData, selectedGroup])

  const ratioMap = useMemo(
    () => parseGroupModelRatioMap(props.value),
    [props.value]
  )

  const allGroupOptions = useMemo(() => {
    const set = new Set<string>(props.groupOptions)
    for (const group of Object.keys(ratioMap)) {
      set.add(group)
    }
    if (set.size === 0) {
      set.add('default')
    }
    return Array.from(set)
  }, [props.groupOptions, ratioMap])

  const emitMap = useCallback(
    (next: GroupModelRatioMap) => {
      props.onChange(JSON.stringify(next, null, 2))
    },
    [props]
  )

  const handleAddRule = useCallback(() => {
    const group = selectedGroup.trim()
    const patterns = selectedPatterns
      .map((item) => item.trim())
      .filter(Boolean)
    const parsedRatio = Number(ratioInput)

    if (!group) {
      setErrorMsg(t('Please select a group'))
      return
    }
    if (patterns.length === 0) {
      setErrorMsg(t('Model pattern cannot be empty'))
      return
    }
    if (
      ratioInput.trim() === '' ||
      !Number.isFinite(parsedRatio) ||
      parsedRatio < 0
    ) {
      setErrorMsg(t('Please enter a non-negative ratio'))
      return
    }

    const nextGroupModels: Record<string, number> = {
      ...(ratioMap[group] ?? {}),
    }
    for (const pattern of patterns) {
      nextGroupModels[pattern] = parsedRatio
    }
    const next: GroupModelRatioMap = { ...ratioMap, [group]: nextGroupModels }
    emitMap(next)
    setSelectedPatterns([])
    setRatioInput('')
    setErrorMsg(null)
  }, [selectedGroup, selectedPatterns, ratioInput, ratioMap, emitMap, t])

  const handleUpdateRatio = useCallback(
    (group: string, pattern: string, nextValue: string) => {
      if (nextValue.trim() === '') return
      const parsed = Number(nextValue)
      if (!Number.isFinite(parsed) || parsed < 0) return
      const next: GroupModelRatioMap = {
        ...ratioMap,
        [group]: { ...(ratioMap[group] ?? {}), [pattern]: parsed },
      }
      emitMap(next)
    },
    [ratioMap, emitMap]
  )

  const handleDeleteRule = useCallback(
    (group: string, pattern: string) => {
      const next: GroupModelRatioMap = { ...ratioMap }
      const models = { ...(next[group] ?? {}) }
      delete models[pattern]
      if (Object.keys(models).length === 0) {
        delete next[group]
      } else {
        next[group] = models
      }
      setRatioDrafts((prev) => {
        const key = `${group}:${pattern}`
        if (!(key in prev)) return prev
        const updated = { ...prev }
        delete updated[key]
        return updated
      })
      emitMap(next)
    },
    [ratioMap, emitMap]
  )

  const entries = useMemo(() => Object.entries(ratioMap), [ratioMap])

  return (
    <Card className='min-w-0 shadow-none'>
      <CardHeader className='gap-2 border-b'>
        <CardTitle>{t('Group model ratio overrides')}</CardTitle>
        <CardDescription>
          {t(
            'Override the group ratio for specific models or wildcard patterns (e.g. gemini*, gpt-4*). Exact matches take precedence over wildcards.'
          )}
        </CardDescription>
      </CardHeader>
      <CardContent className='flex flex-col gap-4 pt-4'>
        <div className='grid gap-3 sm:grid-cols-[minmax(0,11rem)_minmax(0,1fr)_minmax(0,8rem)_auto] sm:items-end'>
          <div className='flex flex-col gap-1.5'>
            <Label>{t('Group')}</Label>
            <Select
              value={selectedGroup}
              onValueChange={(val) => {
                if (val) setSelectedGroup(val)
              }}
            >
              <SelectTrigger>
                <SelectValue placeholder={t('Select group')} />
              </SelectTrigger>
              <SelectContent>
                {allGroupOptions.map((group) => (
                  <SelectItem key={group} value={group}>
                    {group}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className='flex flex-col gap-1.5'>
            <Label>{t('Model or wildcard pattern')}</Label>
            <MultiSelect
              options={modelOptions}
              selected={selectedPatterns}
              onChange={setSelectedPatterns}
              placeholder='gemini* / gpt-4o'
              allowCreate
              maxVisibleChips={4}
            />
          </div>
          <div className='flex flex-col gap-1.5'>
            <Label>{t('Ratio')}</Label>
            <Input
              type='number'
              min={0}
              step='any'
              value={ratioInput}
              onChange={(e) => setRatioInput(e.target.value)}
              placeholder='0.45'
            />
          </div>
          <Button type='button' onClick={handleAddRule}>
            <Plus className='size-4' />
            {t('Add rule')}
          </Button>
        </div>

        {errorMsg ? (
          <p className='text-destructive text-sm'>{errorMsg}</p>
        ) : null}

        {entries.length === 0 ? (
          <EmptyState
            title={t('No group model ratio overrides')}
            description={t(
              'Add rules above to set different ratios for specific models within the same group.'
            )}
          />
        ) : (
          <div className='flex flex-col gap-3'>
            {entries.map(([group, models]) => (
              <div
                key={group}
                className='flex flex-col gap-2 rounded-lg border p-3'
              >
                <div className='flex items-center gap-2'>
                  <StatusBadge variant='neutral'>{group}</StatusBadge>
                  <span className='text-muted-foreground text-xs'>
                    {t('{{count}} rules', {
                      count: Object.keys(models).length,
                    })}
                  </span>
                </div>
                <div className='flex flex-col gap-2'>
                  {Object.entries(models).map(([pattern, ratio]) => {
                    const rowKey = `${group}:${pattern}`
                    return (
                      <div
                        key={rowKey}
                        className='flex flex-wrap items-center justify-between gap-2 rounded-md bg-muted/40 px-3 py-2'
                      >
                        <div className='flex items-center gap-2'>
                          <code className='text-sm font-medium'>{pattern}</code>
                          {pattern.includes('*') ? (
                            <StatusBadge variant='info'>
                              {t('Wildcard')}
                            </StatusBadge>
                          ) : null}
                        </div>
                        <div className='flex items-center gap-2'>
                          <Input
                            type='number'
                            min={0}
                            step='any'
                            className='h-8 w-28'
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
                            onClick={() => handleDeleteRule(group, pattern)}
                            aria-label={t('Delete')}
                          >
                            <Trash2 className='size-4 text-destructive' />
                          </Button>
                        </div>
                      </div>
                    )
                  })}
                </div>
              </div>
            ))}
          </div>
        )}
      </CardContent>
    </Card>
  )
}
