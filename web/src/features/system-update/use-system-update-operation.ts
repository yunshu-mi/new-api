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
import { useMutation } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { useSecureVerification } from '@/features/auth/secure-verification'
import { handleServerError } from '@/lib/handle-server-error'

import {
  installSystemUpdate,
  rollbackSystemUpdate,
  type InstallationState,
} from './api'

type Operation =
  | { kind: 'install'; version: string }
  | { kind: 'rollback'; version: string; backupId: string }

export function useSystemUpdateOperation(
  onAccepted: (state: InstallationState) => void,
  onUnconfirmed: () => void
) {
  const { t } = useTranslation()
  const verification = useSecureVerification()
  const mutation = useMutation({
    meta: { errorToast: false },
    mutationFn: async (action: Operation) => {
      if (action.kind === 'rollback') {
        const proof = await verification.requestVerification({
          scope: 'system.rollback',
          context: { backup_id: action.backupId },
          title: t('Roll back to {{version}}', { version: action.version }),
          description: t(
            'Restore this backup and restart the previous version. Later writes can be lost.'
          ),
        })
        if (proof) {
          return rollbackSystemUpdate(action.backupId, proof.proof_token)
        }
        return
      }
      const proof = await verification.requestVerification({
        scope: 'system.update',
        context: { version: action.version },
        title: t('Install version {{version}}', { version: action.version }),
        description: t(
          'Verify your identity to install this update. Rollback restores the pre-update snapshot and can discard later writes.'
        ),
      })
      if (proof) return installSystemUpdate(action.version, proof.proof_token)
    },
    onSuccess: (state) => {
      if (state) onAccepted(state)
    },
    onError: (error) => {
      handleServerError(error)
      onUnconfirmed()
    },
  })
  return { mutation, verification }
}
