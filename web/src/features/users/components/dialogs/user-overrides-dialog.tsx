/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
import { useQuery } from '@tanstack/react-query'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  getGroups,
  getUser,
  updateUserChannelPriorities,
  updateUserModelRatios,
} from '../../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../../constants'
import type { User } from '../../types'
import {
  parseUserChannelPriorities,
  type UserChannelPriorities,
  UserChannelPrioritiesSection,
} from '../user-channel-priorities-section'
import {
  parseUserGroupModelRatios,
  type UserGroupModelRatios,
  UserModelRatiosSection,
} from '../user-model-ratios-section'
import { useUsers } from '../users-provider'

type UserOverridesDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: User
}

export function UserOverridesDialog(props: UserOverridesDialogProps) {
  const { t } = useTranslation()
  const { triggerRefresh } = useUsers()
  const [isLoading, setIsLoading] = useState(false)
  const [loadFailed, setLoadFailed] = useState(false)
  const [isSaving, setIsSaving] = useState(false)
  const [activeTab, setActiveTab] = useState<'ratios' | 'channels'>('ratios')

  const loadedModelRatios = useRef<UserGroupModelRatios>({})
  const [modelRatios, setModelRatios] = useState<UserGroupModelRatios>({})
  const loadedChannelPriorities = useRef<UserChannelPriorities>({})
  const [channelPriorities, setChannelPriorities] =
    useState<UserChannelPriorities>({})
  const [userGroup, setUserGroup] = useState<string>('')

  const { data: groupsData } = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
    staleTime: 5 * 60 * 1000,
    enabled: props.open,
  })
  const groups = groupsData?.data || []

  const currentUserId = props.currentRow?.id
  const currentUserGroup = props.currentRow?.group

  useEffect(() => {
    loadedModelRatios.current = {}
    setModelRatios({})
    loadedChannelPriorities.current = {}
    setChannelPriorities({})
    setLoadFailed(false)

    if (!props.open || !currentUserId) {
      setIsLoading(false)
      return
    }

    let cancelled = false
    setIsLoading(true)
    setUserGroup(currentUserGroup || 'default')
    getUser(currentUserId)
      .then((result) => {
        if (cancelled) return
        if (result.success && result.data) {
          setUserGroup(result.data.group || currentUserGroup || 'default')
          const parsedRatios = parseUserGroupModelRatios(result.data.setting)
          loadedModelRatios.current = parsedRatios
          setModelRatios(parsedRatios)
          const parsedPriorities = parseUserChannelPriorities(
            result.data.setting
          )
          loadedChannelPriorities.current = parsedPriorities
          setChannelPriorities(parsedPriorities)
        } else {
          setLoadFailed(true)
          handleServerError(result, t('Failed to load'))
        }
      })
      .catch((error) => {
        if (!cancelled) {
          setLoadFailed(true)
          handleServerError(error, t('Failed to load'))
        }
      })
      .finally(() => {
        if (!cancelled) setIsLoading(false)
      })

    return () => {
      cancelled = true
    }
  }, [props.open, currentUserId, currentUserGroup, t])

  const ratioRuleCount = useMemo(
    () =>
      Object.values(modelRatios).reduce(
        (sum, models) => sum + Object.keys(models).length,
        0
      ),
    [modelRatios]
  )

  const channelRuleCount = useMemo(
    () =>
      Object.values(channelPriorities).reduce(
        (sum, models) => sum + Object.keys(models).length,
        0
      ),
    [channelPriorities]
  )

  const handleSave = async () => {
    if (!props.currentRow || loadFailed) return
    setIsSaving(true)
    try {
      const ratiosChanged =
        JSON.stringify(modelRatios) !==
        JSON.stringify(loadedModelRatios.current)
      const prioritiesChanged =
        JSON.stringify(channelPriorities) !==
        JSON.stringify(loadedChannelPriorities.current)

      if (ratiosChanged) {
        const res = await updateUserModelRatios(props.currentRow.id, modelRatios)
        if (!res.success) {
          handleServerError(res, t(ERROR_MESSAGES.UNEXPECTED))
          return
        }
        loadedModelRatios.current = modelRatios
      }

      if (prioritiesChanged) {
        const res = await updateUserChannelPriorities(
          props.currentRow.id,
          channelPriorities
        )
        if (!res.success) {
          handleServerError(res, t(ERROR_MESSAGES.UNEXPECTED))
          return
        }
        loadedChannelPriorities.current = channelPriorities
      }

      toast.success(t(SUCCESS_MESSAGES.USER_UPDATED))
      props.onOpenChange(false)
      triggerRefresh()
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setIsSaving(false)
    }
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      contentClassName='sm:max-w-3xl'
      contentHeight='min(82vh, 720px)'
      title={t('Model ratios & channels')}
      description={
        props.currentRow
          ? t(
              'Configure per-user model ratios and channel priorities for {{username}} ({{group}}).',
              {
                username: props.currentRow.username,
                group: userGroup || props.currentRow.group || 'default',
              }
            )
          : undefined
      }
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => props.onOpenChange(false)}
            disabled={isSaving}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            onClick={handleSave}
            disabled={isLoading || isSaving || loadFailed}
          >
            {isSaving ? t('Saving...') : t('Save changes')}
          </Button>
        </>
      }
    >
      {isLoading ? (
        <LoadingState />
      ) : (
        <Tabs
          value={activeTab}
          onValueChange={(val) => {
            if (val === 'ratios' || val === 'channels') setActiveTab(val)
          }}
          className='flex flex-col gap-4'
        >
          <TabsList className='w-fit'>
            <TabsTrigger value='ratios' className='gap-1.5 px-4'>
              <span>{t('Model ratios')}</span>
              <span className='rounded-full bg-muted px-1.5 py-0.5 text-[11px] leading-none font-medium tabular-nums'>
                {ratioRuleCount}
              </span>
            </TabsTrigger>
            <TabsTrigger value='channels' className='gap-1.5 px-4'>
              <span>{t('Channel priorities')}</span>
              <span className='rounded-full bg-muted px-1.5 py-0.5 text-[11px] leading-none font-medium tabular-nums'>
                {channelRuleCount}
              </span>
            </TabsTrigger>
          </TabsList>

          <TabsContent value='ratios' keepMounted>
            <UserModelRatiosSection
              userGroup={userGroup}
              groupOptions={groups}
              value={modelRatios}
              onChange={setModelRatios}
            />
          </TabsContent>

          <TabsContent value='channels' keepMounted>
            <UserChannelPrioritiesSection
              userGroup={userGroup}
              groupOptions={groups}
              value={channelPriorities}
              onChange={setChannelPriorities}
            />
          </TabsContent>
        </Tabs>
      )}
    </Dialog>
  )
}
