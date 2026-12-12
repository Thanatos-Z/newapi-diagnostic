/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useState, type ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import type { User } from '../../types'
import { UserOverridesDialog } from '../dialogs/user-overrides-dialog'
import {
  parseUserGroupModelRatios,
  type UserGroupModelRatios,
  UserModelRatiosSection,
} from '../user-model-ratios-section'

const {
  mockGetGroups,
  mockGetUser,
  mockUpdateUserModelRatios,
  mockUpdateUserChannelPriorities,
  mockTriggerRefresh,
} = vi.hoisted(() => ({
  mockGetGroups: vi.fn(),
  mockGetUser: vi.fn(),
  mockUpdateUserModelRatios: vi.fn(),
  mockUpdateUserChannelPriorities: vi.fn(),
  mockTriggerRefresh: vi.fn(),
}))

vi.mock('../../api', () => ({
  getGroups: mockGetGroups,
  getUser: mockGetUser,
  updateUserModelRatios: mockUpdateUserModelRatios,
  updateUserChannelPriorities: mockUpdateUserChannelPriorities,
}))

vi.mock('../users-provider', () => ({
  useUsers: () => ({ triggerRefresh: mockTriggerRefresh }),
}))

vi.mock('@/lib/api', () => ({
  api: {
    get: vi.fn(async () => ({
      data: { success: true, data: { group_models: {}, all_models: [] } },
    })),
  },
}))

vi.mock('@/lib/handle-server-error', () => ({
  handleServerError: vi.fn(),
}))

function TestWrapper(props: { children: ReactNode }) {
  const [queryClient] = useState(
    () =>
      new QueryClient({
        defaultOptions: { queries: { retry: false } },
      })
  )
  return (
    <QueryClientProvider client={queryClient}>
      {props.children}
    </QueryClientProvider>
  )
}

function createUser(overrides: Partial<User> & { id: number; username: string }): User {
  return {
    display_name: overrides.username,
    quota: 1000,
    used_quota: 0,
    request_count: 0,
    group: 'default',
    status: 1,
    role: 1,
    ...overrides,
  }
}

describe('user model ratio overrides', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockGetGroups.mockResolvedValue({
      success: true,
      data: ['default', 'vip'],
    })
  })

  it('rejects non-numeric JSON values instead of coercing to 0 while accepting 0 and positive numbers', () => {
    const setting = JSON.stringify({
      group_model_ratios: {
        vip: {
          'free-model': 0,
          'gpt-4o': 0.45,
          'null-ratio': null,
          'empty-ratio': '',
          'false-ratio': false,
          'array-ratio': [],
          'negative-ratio': -1,
        },
      },
      model_ratios: {
        'legacy-free': 0,
        'legacy-valid': 1.5,
        'legacy-null': null,
        'legacy-empty': '',
        'legacy-false': false,
      },
    })

    expect(parseUserGroupModelRatios(setting)).toEqual({
      vip: {
        'free-model': 0,
        'gpt-4o': 0.45,
      },
      '*': {
        'legacy-free': 0,
        'legacy-valid': 1.5,
      },
    })
  })

  it('does not emit 0 when clearing an inline ratio input and restores value on blur', () => {
    const onChange = vi.fn<(next: UserGroupModelRatios) => void>()
    render(
      <TestWrapper>
        <UserModelRatiosSection
          userGroup='vip'
          groupOptions={['default', 'vip']}
          value={{ vip: { 'gpt-4o': 0.45 } }}
          onChange={onChange}
        />
      </TestWrapper>
    )

    const ratioInput = screen.getByRole('spinbutton', { name: 'Ratio' })
    expect(ratioInput).toHaveValue(0.45)

    fireEvent.change(ratioInput, { target: { value: '' } })
    expect(ratioInput).toHaveValue(null)
    expect(onChange).not.toHaveBeenCalled()

    fireEvent.blur(ratioInput)
    expect(ratioInput).toHaveValue(0.45)

    fireEvent.change(ratioInput, { target: { value: '0.75' } })
    expect(onChange).toHaveBeenCalledWith({ vip: { 'gpt-4o': 0.75 } })
  })

  it('clears previous user rules and disables Save when loading the next user fails', async () => {
    const userA = createUser({ id: 1, username: 'alice', group: 'vip' })
    const userB = createUser({ id: 2, username: 'bob', group: 'default' })

    mockGetUser.mockResolvedValueOnce({
      success: true,
      data: {
        ...userA,
        setting: JSON.stringify({
          group_model_ratios: { vip: { 'gpt-4o': 0.5 } },
        }),
      },
    })
    mockGetUser.mockRejectedValueOnce(new Error('network error'))

    const { rerender } = render(
      <TestWrapper>
        <UserOverridesDialog
          open
          currentRow={userA}
          onOpenChange={vi.fn()}
        />
      </TestWrapper>
    )

    await waitFor(() => {
      expect(screen.getByText('gpt-4o')).toBeVisible()
    })
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()

    rerender(
      <TestWrapper>
        <UserOverridesDialog
          open
          currentRow={userB}
          onOpenChange={vi.fn()}
        />
      </TestWrapper>
    )

    await waitFor(() => {
      expect(mockGetUser).toHaveBeenCalledWith(2)
      expect(screen.queryByText('gpt-4o')).not.toBeInTheDocument()
      expect(
        screen.getByRole('button', { name: 'Save changes' })
      ).toBeDisabled()
    })
  })
})
