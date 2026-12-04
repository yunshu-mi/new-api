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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { handleServerError } from '@/lib/handle-server-error'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { fetchInstallationState, installSystemUpdate } from './api'

const stateKey = ['system-update-installation'] as const

export function SystemUpdateInstallation(props: {
  open: boolean
  version?: string
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const cancelVerification = verification.cancel
  const state = useQuery({
    queryKey: stateKey,
    queryFn: ({ signal }) => fetchInstallationState(signal),
    enabled: props.open,
    retry: false,
    meta: { errorToast: false },
    refetchInterval: (query) =>
      props.open && query.state.data?.phase === 'running' ? 2000 : false,
  })
  const phase = state.data?.phase
  useEffect(() => {
    if (phase === 'succeeded') {
      void queryClient.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
    }
  }, [phase, queryClient])
  useEffect(() => {
    if (!props.open) cancelVerification()
  }, [props.open, cancelVerification])

  const install = useMutation({
    meta: { errorToast: false },
    mutationFn: async (version: string) => {
      const proof = await verification.requestVerification({
        scope: 'system.update',
        context: { version },
        title: t('Install version {{version}}', { version }),
        description: t(
          'Verify your identity to install this update. Rollback restores the pre-update snapshot and can discard later writes.'
        ),
      })
      if (proof) return installSystemUpdate(version, proof.proof_token)
    },
    onSuccess: (next) => {
      if (next) queryClient.setQueryData(stateKey, next)
    },
    onError: (error) => {
      handleServerError(error)
      void queryClient.invalidateQueries({ queryKey: stateKey })
    },
  })

  if (!props.open) return null

  let message: string | undefined
  switch (phase) {
    case 'disabled':
    case 'unavailable':
      message = t('Host updater is unavailable')
      break
    case 'running':
      message = t('Installing update')
      break
    case 'succeeded':
      message = t('Update completed')
      break
    case 'rolled_back':
      message = t('Update failed. The previous version was restored.')
      break
    case 'manual_intervention':
      message = t('Automatic recovery failed. Check the host updater logs.')
      break
    case 'image_unavailable':
      message = t('The release image is not ready. Try again later.')
      break
    case 'backup_failed':
      message = t('The update stopped because the backup failed.')
      break
    case undefined:
    case 'idle':
      break
    default:
      message = t('Update failed. Check the host updater logs.')
  }
  if (state.isError && !phase) message = t('Host updater is unavailable')
  const version = props.version
  const recoveryNeeded =
    phase === 'startup_failed' ||
    phase === 'health_failed' ||
    phase === 'interrupted' ||
    phase === 'manual_intervention'

  return (
    <>
      {message && (
        <p role='status' className='text-sm'>
          {message}
        </p>
      )}
      {version && phase && phase !== 'disabled' && phase !== 'unavailable' && (
        <Button
          type='button'
          disabled={
            phase === 'running' ||
            state.isError ||
            install.isPending ||
            recoveryNeeded
          }
          onClick={() => install.mutate(version)}
        >
          {t('Install update')}
        </Button>
      )}
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
