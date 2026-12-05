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
import type { TFunction } from 'i18next'
import {
  ArrowUpCircle,
  RefreshCw,
  ShieldCheck,
  TriangleAlert,
} from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button, buttonVariants } from '@/components/ui/button'
import { TitledCard } from '@/components/ui/titled-card'
import { SecureVerificationDialog } from '@/features/auth/secure-verification'
import { formatTimestamp } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import {
  checkUpdateSources,
  fetchUpdatePanel,
  fetchLatestSystemRelease,
  officialUpdateSources,
  saveUpdateSources,
  sameUpdateSources,
  UpdateCheckError,
  type UpdatePreflight,
  type UpdateSources,
} from './api'
import { compareSystemVersions, managedReleaseRepository } from './releases'
import {
  SystemUpdateBackups,
  SystemUpdateProgress,
} from './system-update-history'
import { SystemUpdateSources } from './system-update-sources'
import { getUpdateErrorMessage } from './use-system-update'
import { useSystemUpdateOperation } from './use-system-update-operation'

const panelKey = ['system-update-panel'] as const

function checkLabel(t: TFunction, name: string) {
  switch (name) {
    case 'updater':
      return t('Host updater')
    case 'deployment':
      return t('Docker Compose deployment')
    case 'backup':
      return t('Backup program')
    case 'release':
      return t('Release source')
    case 'official_release':
      return t('Official release verification')
    case 'image':
      return t('Image manifest')
    default:
      return name
  }
}

export function SystemUpdatePanel(props: {
  version?: string | null
  startTime?: number | null
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [draft, setDraft] = useState<UpdateSources | null>(null)
  const [check, setCheck] = useState<UpdatePreflight | null>(null)
  const panel = useQuery({
    queryKey: panelKey,
    queryFn: ({ signal }) => fetchUpdatePanel(signal),
    refetchInterval: (query) =>
      query.state.data?.phase === 'running' ? 2000 : 15000,
    retry: false,
    meta: { errorToast: false },
  })
  const publicRelease = useQuery({
    queryKey: [
      'system-update-panel',
      'public-release',
      managedReleaseRepository,
    ],
    queryFn: ({ signal }) =>
      fetchLatestSystemRelease(signal, managedReleaseRepository),
    enabled: false,
    retry: false,
    meta: { errorToast: false },
  })
  const refresh = () => void client.invalidateQueries({ queryKey: panelKey })
  const state = panel.data
  const phase = state?.phase
  const connected = Boolean(state?.sources) && !panel.isError
  const saved = state?.sources ?? officialUpdateSources
  const selected = draft ?? saved
  const dirty = !sameUpdateSources(selected, saved)
  const current = props.version || check?.current
  const checkedSources =
    check && sameUpdateSources(check.sources, selected) ? check : null
  const checks = checkedSources?.checks ?? [
    { name: 'updater', passed: connected },
  ]
  const currentMatches = !props.version || check?.current === props.version
  const running = phase === 'running'
  const recoveryRequired =
    phase === 'manual_intervention' ||
    phase === 'interrupted' ||
    phase === 'health_failed' ||
    phase === 'startup_failed'

  useEffect(() => {
    if (phase === 'succeeded' || phase === 'rolled_back') {
      void client.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
    }
  }, [client, phase])

  const checkMutation = useMutation({
    mutationFn: checkUpdateSources,
    meta: { errorToast: false },
    onSuccess: setCheck,
    onError: (error) => {
      setCheck(null)
      handleServerError(error)
    },
  })
  const saveMutation = useMutation({
    mutationFn: saveUpdateSources,
    meta: { errorToast: false },
    onSuccess: (next) => {
      client.setQueryData(panelKey, next)
      setDraft(null)
      setCheck(null)
    },
    onError: (error) => handleServerError(error),
  })
  const { mutation: operation, verification } = useSystemUpdateOperation(
    (next) => {
      client.setQueryData(panelKey, { ...state, ...next })
      setCheck(null)
    },
    refresh
  )
  const busy =
    running ||
    checkMutation.isPending ||
    publicRelease.isFetching ||
    saveMutation.isPending ||
    operation.isPending
  const latest = connected
    ? checkedSources?.latest
    : publicRelease.data?.tag_name
  const publishedAt = connected
    ? checkedSources?.published_at
    : publicRelease.data?.published_at
  const comparison = compareSystemVersions(current, latest)
  const mayInstall =
    connected &&
    !busy &&
    !recoveryRequired &&
    !dirty &&
    currentMatches &&
    checkedSources?.can_install &&
    checkedSources.latest
  let versionStatus = t('Not checked')
  if (comparison === -1) {
    versionStatus = t('Update available')
  } else if (comparison === 0) {
    versionStatus = t('Up to date')
  } else if (latest) {
    versionStatus = t('Checked')
  }
  const date = publishedAt ? Date.parse(publishedAt) : Number.NaN
  const unavailable = !running && (panel.isError || (state && !connected))

  return (
    <div className='flex min-w-0 flex-col gap-4'>
      <div className='flex flex-wrap items-start justify-between gap-3'>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Check for stable releases and install after verifying backups and service health.'
          )}
        </p>
        <Button
          variant='outline'
          size='sm'
          disabled={panel.isPending || busy || (connected && dirty)}
          onClick={() => {
            if (connected) {
              checkMutation.mutate(saved)
            } else {
              void publicRelease.refetch({ cancelRefetch: false })
            }
          }}
        >
          <RefreshCw data-icon='inline-start' aria-hidden='true' />
          {checkMutation.isPending || publicRelease.isFetching
            ? t('Checking updates...')
            : t('Check for updates')}
        </Button>
      </div>

      {unavailable && (
        <Alert>
          <TriangleAlert aria-hidden='true' />
          <AlertTitle>{t('Host updater is unavailable')}</AlertTitle>
          <AlertDescription>
            {t(
              'Install the host updater and mount its Unix socket in the application container.'
            )}{' '}
            <a
              href={`https://github.com/${managedReleaseRepository}/blob/HEAD/README.zh_CN.md#后台安装正式版本`}
              target='_blank'
              rel='noreferrer'
            >
              {t('Setup guide')}
            </a>
          </AlertDescription>
        </Alert>
      )}
      {running && panel.isError && (
        <Alert role='status'>
          <RefreshCw aria-hidden='true' />
          <AlertDescription>
            {t('Waiting for the service to reconnect')}
          </AlertDescription>
        </Alert>
      )}

      <SystemUpdateSources
        value={selected}
        connected={connected}
        busy={busy}
        check={checkedSources}
        dirty={dirty}
        onChange={setDraft}
        onTest={() => checkMutation.mutate(selected)}
        onSave={() => saveMutation.mutate(selected)}
      />

      <div className='grid gap-4 xl:grid-cols-[minmax(0,2fr)_minmax(16rem,1fr)]'>
        <TitledCard
          title={t('Available versions')}
          icon={<ArrowUpCircle className='size-4' aria-hidden='true' />}
          action={<Badge variant='outline'>{versionStatus}</Badge>}
          disableHoverEffect
        >
          <dl className='grid gap-4 sm:grid-cols-2'>
            <div>
              <dt className='text-muted-foreground text-sm'>
                {t('Current version')}
              </dt>
              <dd className='mt-1 text-xl font-semibold break-all'>
                {current || t('Unknown')}
              </dd>
            </div>
            <div>
              <dt className='text-muted-foreground text-sm'>
                {t('Latest version')}
              </dt>
              <dd className='mt-1 text-xl font-semibold break-all'>
                {latest || t('Not checked')}
              </dd>
            </div>
          </dl>
          <dl className='mt-4 grid gap-x-4 gap-y-2 text-sm sm:grid-cols-[max-content_1fr]'>
            <dt className='text-muted-foreground'>{t('Deployment method')}</dt>
            <dd>{connected ? 'Docker Compose' : t('Unavailable')}</dd>
            {props.startTime ? (
              <>
                <dt className='text-muted-foreground'>{t('Uptime since')}</dt>
                <dd className='tabular-nums'>
                  {formatTimestamp(props.startTime)}
                </dd>
              </>
            ) : null}
            <dt className='text-muted-foreground'>{t('Published at')}</dt>
            <dd className='tabular-nums'>
              {Number.isFinite(date) ? formatTimestamp(date / 1000) : '—'}
            </dd>
            <dt className='text-muted-foreground'>{t('Repository')}</dt>
            <dd>
              <a
                className='hover:underline'
                href={`https://github.com/${managedReleaseRepository}`}
                target='_blank'
                rel='noreferrer'
              >
                {managedReleaseRepository}
              </a>
            </dd>
          </dl>
          {!connected && publicRelease.isError && (
            <p className='text-destructive mt-4 text-sm' role='alert'>
              {getUpdateErrorMessage(
                publicRelease.error instanceof UpdateCheckError
                  ? publicRelease.error.code
                  : 'network',
                t
              )}
            </p>
          )}
          {!connected && publicRelease.isSuccess && !publicRelease.data && (
            <p className='text-muted-foreground mt-4 text-sm' role='status'>
              {t('No newer version available.')}
            </p>
          )}
          <div className='border-border mt-4 flex flex-wrap justify-end gap-2 border-t pt-4'>
            {latest && (
              <a
                className={buttonVariants({ variant: 'outline', size: 'sm' })}
                href={`https://github.com/${managedReleaseRepository}/releases/tag/${encodeURIComponent(latest)}`}
                target='_blank'
                rel='noreferrer'
              >
                {t('Go to GitHub')}
              </a>
            )}
            <Button
              size='sm'
              disabled={!mayInstall}
              onClick={() => {
                if (mayInstall) {
                  operation.mutate({ kind: 'install', version: mayInstall })
                }
              }}
            >
              {t('Install update')}
            </Button>
          </div>
        </TitledCard>

        <TitledCard
          title={t('Pre-update checks')}
          icon={<ShieldCheck className='size-4' aria-hidden='true' />}
          disableHoverEffect
        >
          <ul className='divide-border divide-y'>
            {checks.map((item) => (
              <li
                key={item.name}
                className='flex flex-wrap items-center justify-between gap-3 py-2 first:pt-0'
              >
                <span className='font-medium'>{checkLabel(t, item.name)}</span>
                <Badge variant={item.passed ? 'secondary' : 'destructive'}>
                  {item.passed ? t('Passed') : t('Failed')}
                </Badge>
              </li>
            ))}
          </ul>
        </TitledCard>
      </div>

      <SystemUpdateProgress state={state} />
      <SystemUpdateBackups
        backups={state?.backups ?? []}
        version={current}
        disabled={!connected || busy || recoveryRequired}
        onRollback={(backup) =>
          operation.mutate({
            kind: 'rollback',
            version: backup.version,
            backupId: backup.id,
          })
        }
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
