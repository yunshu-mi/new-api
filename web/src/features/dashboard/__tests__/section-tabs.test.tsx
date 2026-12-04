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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api'

import { Dashboard } from '..'

it('keeps the card background when switching between dashboard sections', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: [] } })
  const root = createRootRoute()
  const layout = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const dashboard = createRoute({
    getParentRoute: () => layout,
    path: '/dashboard/$section',
    component: Dashboard,
  })
  const router = createRouter({
    routeTree: root.addChildren([layout.addChildren([dashboard])]),
    history: createMemoryHistory({ initialEntries: ['/dashboard/flow'] }),
  })

  render(
    <QueryClientProvider client={new QueryClient()}>
      <TooltipProvider>
        <RouterProvider router={router} />
      </TooltipProvider>
    </QueryClientProvider>
  )

  const flow = await screen.findByRole('tab', { name: 'Flow', selected: true })
  expect(flow.closest('[role="tablist"]')).toHaveClass('bg-card')

  await userEvent.click(
    screen.getByRole('tab', { name: 'Model Call Analytics' })
  )

  const models = await screen.findByRole('tab', {
    name: 'Model Call Analytics',
    selected: true,
  })
  expect(models.closest('[role="tablist"]')).toHaveClass('bg-card')
  expect(flow).toHaveAttribute('aria-selected', 'false')
})
