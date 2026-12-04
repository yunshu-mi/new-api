import type { TFunction } from 'i18next'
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
import { Archive, History, RotateCcw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { TitledCard } from '@/components/ui/titled-card'
import { formatTimestamp } from '@/lib/format'

import type { InstallationState, UpdateBackup } from './api'
import { compareSystemVersions } from './releases'

function progressLabel(t: TFunction, stage: string): string {
  switch (stage) {
    case 'queued':
      return t('Operation queued')
    case 'checking':
      return t('Checking for updates')
    case 'pulling':
      return t('Pulling the release image')
    case 'stopping':
      return t('Stopping the application')
    case 'backing_up':
      return t('Creating and verifying the backup')
    case 'verifying_backup':
      return t('Verifying the backup')
    case 'migrating':
      return t('Migrating the database')
    case 'starting':
      return t('Starting the application')
    case 'health_check':
      return t('Checking service health')
    case 'restoring':
      return t('Restoring the previous version')
    case 'running':
      return t('Installing update')
    case 'succeeded':
      return t('Update completed')
    case 'rolled_back':
      return t('Previous version restored')
    case 'backup_failed':
      return t('The update stopped because the backup failed.')
    case 'backup_unavailable':
      return t('Backup is unavailable')
    case 'manual_intervention':
    case 'interrupted':
      return t('Manual recovery required')
    default:
      return t('Update failed')
  }
}

export function SystemUpdateProgress(props: { state?: InstallationState }) {
  const { t } = useTranslation()
  const events = props.state?.events ?? []
  const phase = props.state?.phase
  const visible = phase && !['idle', 'unavailable', 'disabled'].includes(phase)
  let label = visible ? progressLabel(t, phase) : t('Not checked')
  if (phase === 'running' && props.state?.operation === 'rollback') {
    label = t('Restoring the previous version')
  }

  return (
    <TitledCard
      title={t('Update progress')}
      icon={<History className='size-4' aria-hidden='true' />}
      action={<Badge variant='outline'>{label}</Badge>}
      disableHoverEffect
    >
      {events.length ? (
        <ol
          role='log'
          aria-live='polite'
          className='divide-border divide-y text-sm'
        >
          {events.map((event) => (
            <li
              key={`${event.sequence}-${event.at}`}
              className='flex flex-wrap items-baseline gap-x-4 gap-y-1 py-2'
            >
              <time
                className='text-muted-foreground text-xs tabular-nums'
                dateTime={new Date(event.at * 1000).toISOString()}
              >
                {formatTimestamp(event.at)}
              </time>
              <span>{progressLabel(t, event.stage)}</span>
            </li>
          ))}
        </ol>
      ) : (
        <p className='text-muted-foreground text-sm'>
          {t('No update operations yet.')}
        </p>
      )}
    </TitledCard>
  )
}

export function SystemUpdateBackups(props: {
  backups: UpdateBackup[]
  version?: string | null
  disabled: boolean
  onRollback: (backup: UpdateBackup) => void
}) {
  const { t } = useTranslation()
  return (
    <TitledCard
      title={t('Backups and rollback')}
      icon={<Archive className='size-4' aria-hidden='true' />}
      disableHoverEffect
    >
      {props.backups.length ? (
        <ul className='divide-border divide-y'>
          {props.backups.map((backup) => (
            <li
              key={backup.id}
              className='flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0'
            >
              <div className='min-w-0'>
                <p className='font-medium'>{backup.version}</p>
                <p className='text-muted-foreground text-xs tabular-nums'>
                  {formatTimestamp(backup.created_at)}
                </p>
              </div>
              <Button
                type='button'
                variant='outline'
                size='sm'
                aria-label={t('Roll back to {{version}}', {
                  version: backup.version,
                })}
                disabled={
                  props.disabled ||
                  compareSystemVersions(backup.version, props.version) !== -1
                }
                onClick={() => props.onRollback(backup)}
              >
                <RotateCcw data-icon='inline-start' aria-hidden='true' />
                {t('Roll back')}
              </Button>
            </li>
          ))}
        </ul>
      ) : (
        <div className='flex flex-wrap items-center justify-between gap-3'>
          <p className='text-muted-foreground text-sm'>
            {t('No verified backups')}
          </p>
          <Button type='button' variant='outline' size='sm' disabled>
            <RotateCcw data-icon='inline-start' aria-hidden='true' />
            {t('Roll back')}
          </Button>
        </div>
      )}
    </TitledCard>
  )
}
