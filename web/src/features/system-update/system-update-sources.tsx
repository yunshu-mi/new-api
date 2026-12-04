import { Network } from 'lucide-react'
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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { TitledCard } from '@/components/ui/titled-card'
import { cn } from '@/lib/utils'

import {
  officialUpdateSources,
  sameUpdateSources,
  type UpdatePreflight,
  type UpdateSources,
} from './api'

const accelerated: UpdateSources = { github: 'proxy', registry: 'mirror' }

export function SystemUpdateSources(props: {
  value: UpdateSources
  check: UpdatePreflight | null
  connected: boolean
  busy: boolean
  dirty: boolean
  onChange: (value: UpdateSources) => void
  onTest: () => void
  onSave: () => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const disabled = !props.connected || props.busy
  let preset = ''
  if (sameUpdateSources(props.value, officialUpdateSources)) preset = 'direct'
  if (sameUpdateSources(props.value, accelerated)) preset = 'mirror'
  const sourceChecks = props.check?.checks.filter((check) =>
    ['release', 'official_release', 'image'].includes(check.name)
  )
  let result = t('Not checked')
  if (sourceChecks?.length) {
    result = sourceChecks.every((check) => check.passed)
      ? t('Passed')
      : t('Failed')
  }

  return (
    <TitledCard
      title={t('Update sources')}
      icon={<Network className='size-4' aria-hidden='true' />}
      action={
        props.connected ? undefined : (
          <Badge variant='secondary'>{t('Unavailable')}</Badge>
        )
      }
      disableHoverEffect
    >
      <div className='space-y-4'>
        <RadioGroup
          aria-label={t('Update sources')}
          className='grid gap-3 sm:grid-cols-2'
          value={preset}
          onValueChange={(value) =>
            props.onChange(
              value === 'mirror' ? accelerated : officialUpdateSources
            )
          }
        >
          {[
            {
              value: 'direct',
              title: t('Direct connection'),
              detail: 'GitHub + GHCR',
            },
            {
              value: 'mirror',
              title: t('Mirror acceleration'),
              detail: 'GH-Proxy + ghcr.nju.edu.cn',
            },
          ].map((option) => (
            <Label
              key={option.value}
              className={cn(
                'border-border flex gap-3 rounded-lg border px-4 py-3',
                !disabled && 'cursor-pointer',
                option.value === preset && 'border-primary/50 bg-primary/5',
                disabled && 'opacity-60'
              )}
            >
              <RadioGroupItem value={option.value} disabled={disabled} />
              <span className='flex min-w-0 flex-col gap-1'>
                <span className='font-semibold'>{option.title}</span>
                <span className='text-muted-foreground text-xs wrap-anywhere'>
                  {option.detail}
                </span>
              </span>
            </Label>
          ))}
        </RadioGroup>
        <dl className='grid gap-x-5 gap-y-2 text-sm sm:grid-cols-[max-content_1fr]'>
          <dt className='text-muted-foreground'>{t('Release source')}</dt>
          <dd>
            {props.value.github === 'proxy' ? 'GH-Proxy → GitHub' : 'GitHub'}
          </dd>
          <dt className='text-muted-foreground'>
            {t('Container image source')}
          </dt>
          <dd className='font-mono text-xs wrap-anywhere'>
            {props.value.registry === 'mirror' ? 'ghcr.nju.edu.cn' : 'ghcr.io'}
            /yunshu-mi/new-api
          </dd>
        </dl>
        <details className='text-sm'>
          <summary className='text-muted-foreground cursor-pointer'>
            {t('Configure sources separately')}
          </summary>
          <div className='mt-3 grid gap-3 sm:grid-cols-2'>
            <div className='grid gap-2'>
              <Label htmlFor={`${id}-github`}>{t('Release source')}</Label>
              <NativeSelect
                id={`${id}-github`}
                disabled={disabled}
                value={props.value.github}
                onChange={(event) =>
                  props.onChange({
                    ...props.value,
                    github: event.target.value === 'proxy' ? 'proxy' : 'direct',
                  })
                }
              >
                <NativeSelectOption value='direct'>GitHub</NativeSelectOption>
                <NativeSelectOption value='proxy'>GH-Proxy</NativeSelectOption>
              </NativeSelect>
            </div>
            <div className='grid gap-2'>
              <Label htmlFor={`${id}-registry`}>
                {t('Container image source')}
              </Label>
              <NativeSelect
                id={`${id}-registry`}
                disabled={disabled}
                value={props.value.registry}
                onChange={(event) =>
                  props.onChange({
                    ...props.value,
                    registry:
                      event.target.value === 'mirror' ? 'mirror' : 'direct',
                  })
                }
              >
                <NativeSelectOption value='direct'>ghcr.io</NativeSelectOption>
                <NativeSelectOption value='mirror'>
                  ghcr.nju.edu.cn
                </NativeSelectOption>
              </NativeSelect>
            </div>
          </div>
        </details>
        <div className='border-border flex flex-wrap items-center justify-between gap-3 border-t pt-4'>
          <div
            role='status'
            className='text-muted-foreground flex gap-2 text-sm'
          >
            <span>{t('Connectivity')}</span>
            <span className='font-medium'>{result}</span>
          </div>
          <div className='flex flex-wrap gap-2'>
            <Button
              variant='outline'
              size='sm'
              disabled={disabled}
              onClick={props.onTest}
            >
              {t('Test connectivity')}
            </Button>
            <Button
              size='sm'
              disabled={disabled || !props.dirty}
              onClick={props.onSave}
            >
              {t('Save update sources')}
            </Button>
          </div>
        </div>
      </div>
    </TitledCard>
  )
}
