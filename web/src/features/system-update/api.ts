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
import { api } from '@/lib/api'
import { authRequestOptions, authResult } from '@/lib/secure-verification'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  getSystemReleaseRepository,
  isManagedStableTag,
  managedReleaseRepository,
  selectLatestRelease,
  type SystemRelease,
} from './releases'

export type InstallationState = {
  phase: string
  version?: string
  operation?: string
  sources?: UpdateSources
  events?: { stage: string; at: number; sequence: number }[]
  backups?: UpdateBackup[]
  preflight?: UpdatePreflight
}

export async function fetchInstallationState(signal: AbortSignal) {
  const response = await api.get<{ success: boolean; data: InstallationState }>(
    '/api/system-update',
    { signal, skipErrorHandler: true }
  )
  return requireServerSuccess(response.data).data
}

export function installSystemUpdate(version: string, proof: string) {
  return authResult<InstallationState>(
    api.post(
      '/api/system-update',
      { version },
      {
        ...authRequestOptions,
        headers: { 'X-Security-Proof': proof },
        singleUseAuthorization: true,
      }
    )
  )
}

export type UpdateSources = {
  github: 'direct' | 'proxy'
  registry: 'direct' | 'mirror'
}

export const officialUpdateSources: UpdateSources = {
  github: 'direct',
  registry: 'direct',
}

export type UpdatePreflight = {
  sources: UpdateSources
  current?: string
  latest?: string
  published_at?: string
  checks: { name: string; passed: boolean }[]
  can_install: boolean
}

export type UpdateBackup = { id: string; version: string; created_at: number }

export function sameUpdateSources(a: UpdateSources, b: UpdateSources) {
  return a.github === b.github && a.registry === b.registry
}

export async function fetchUpdatePanel(signal: AbortSignal) {
  const response = await api.get<{ success: boolean; data: InstallationState }>(
    '/api/system-update/panel',
    { signal, skipErrorHandler: true }
  )
  const state = requireServerSuccess(response.data).data
  if (state.phase === 'unavailable') {
    throw new Error('Host updater is unavailable')
  }
  return state
}

export async function checkUpdateSources(sources: UpdateSources) {
  const result = await authResult<InstallationState>(
    api.post('/api/system-update/check', sources, authRequestOptions)
  )
  return result.preflight ?? null
}

export function saveUpdateSources(sources: UpdateSources) {
  return authResult<InstallationState>(
    api.put('/api/system-update/source', sources, authRequestOptions)
  )
}

export function rollbackSystemUpdate(backupId: string, proof: string) {
  return authResult<InstallationState>(
    api.post(
      '/api/system-update/rollback',
      { backup_id: backupId },
      {
        ...authRequestOptions,
        headers: { 'X-Security-Proof': proof },
        singleUseAuthorization: true,
      }
    )
  )
}

export type UpdateCheckErrorCode =
  | 'network'
  | 'rate-limit'
  | 'timeout'
  | 'payload'

export class UpdateCheckError extends Error {
  constructor(public readonly code: UpdateCheckErrorCode) {
    super(code)
    this.name = 'UpdateCheckError'
  }
}

export async function fetchLatestSystemRelease(
  signal: AbortSignal
): Promise<SystemRelease | null> {
  const controller = new AbortController()
  const cancel = () => controller.abort()
  signal.addEventListener('abort', cancel, { once: true })
  if (signal.aborted) controller.abort()
  const timeout = setTimeout(cancel, 10_000)

  try {
    const repository = getSystemReleaseRepository()
    const managed = repository === managedReleaseRepository
    const path = managed ? '/latest' : '?per_page=100'
    const response = await fetch(
      `https://api.github.com/repos/${repository}/releases${path}`,
      {
        credentials: 'omit',
        headers: { Accept: 'application/vnd.github+json' },
        signal: controller.signal,
      }
    )
    if (response.status === 403 || response.status === 429) {
      throw new UpdateCheckError('rate-limit')
    }
    if (managed && response.status === 404) return null
    if (!response.ok) throw new UpdateCheckError('network')

    try {
      const payload = await response.json()
      if (!managed) return selectLatestRelease(payload)
      const release = selectLatestRelease([payload])
      return release &&
        !release.prerelease &&
        isManagedStableTag(release.tag_name)
        ? release
        : null
    } catch (error) {
      if (controller.signal.aborted) throw error
      throw new UpdateCheckError('payload')
    }
  } catch (error) {
    if (signal.aborted) throw error
    if (controller.signal.aborted) throw new UpdateCheckError('timeout')
    if (error instanceof UpdateCheckError) throw error
    throw new UpdateCheckError('network')
  } finally {
    clearTimeout(timeout)
    signal.removeEventListener('abort', cancel)
  }
}
