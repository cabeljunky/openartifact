<!--
SPDX-FileCopyrightText: The OpenArtifact Authors

SPDX-License-Identifier: AGPL-3.0-or-later
-->

<!-- Vulnerabilities found in a package or an image, a page at a time. The last column is the caller's: where the finding is. -->
<template>
  <div>
    <ListTable
      :columns="columns"
      :rows="rows.slice((page - 1) * limit, page * limit)"
      row-key="key"
      :caption="t('artifact.layers.vulnerabilities')"
      :loading="loading"
      :error="error"
      :total="rows.length"
      :page="page"
      :limit="limit"
      :filtered="filtered"
      :empty-title="emptyTitle"
      :empty-hint="emptyHint"
      @update:page="page = $event"
      @clear="emit('clear')"
      @retry="emit('retry')"
    >
      <template #cell-id="{ row }"><button type="button" class="text-left font-mono text-xs text-primary hover:underline" :title="row.summary" data-testid="finding-open" @click="show(row)">{{ row.id }}</button></template>
      <template #cell-severity="{ row }">
        <span class="inline-flex items-center gap-2"><SeverityBadge :severity="severityOf(row.severity)" /><span v-if="row.cvss > 0" class="font-mono text-xs text-muted">{{ formatNumber(row.cvss) }}</span></span>
      </template>
      <template #cell-package="{ row }"><span class="block truncate font-mono text-xs" :title="row.package || unnamed">{{ row.package || unnamed }}</span></template>
      <template #cell-fixed_in="{ row }"><span class="break-all font-mono text-xs">{{ row.fixed_in || '–' }}</span></template>
      <template #cell-where="{ row }"><slot name="where" :row="row" /></template>
    </ListTable>
    <VulnerabilityDrawer v-if="shown" :open="detailsOpen" :vuln="shown" :artifact="artifact" @close="detailsOpen = false" />
  </div>
</template>

<script setup lang="ts" generic="Row extends ImageFinding | PackageFinding">
import { computed, defineAsyncComponent, ref } from 'vue'
import ListTable, { type ListColumn } from '../ui/ListTable.vue'
import SeverityBadge, { type Severity } from '../ui/SeverityBadge.vue'
import type { VulnFinding } from '../../api/security'
import { severityPriority } from '../../lib/exploitPriority'
import type { ImageFinding } from '../../lib/imageLayers'
import type { PackageFinding } from '../../lib/packageContents'
import { formatNumber } from '../../lib/intl'
import { t } from '../../i18n'

// Loads with the first vulnerability that is opened.
const VulnerabilityDrawer = defineAsyncComponent(() => import('../security/VulnerabilityDrawer.vue'))

const props = withDefaults(
  defineProps<{
    /** Every finding that matches the filters, not only those of the page. */
    rows: Row[]
    /** The package or image of the findings, as `name@version`. */
    artifact: string
    /** Header and alignment of the last column. */
    where: Omit<ListColumn, 'key'>
    limit: number
    loading: boolean
    error: string
    filtered: boolean
    emptyTitle: string
    emptyHint?: string
    /** Shown for a finding that names no package. */
    unnamed?: string
  }>(),
  { emptyHint: undefined, unnamed: '–' },
)
const page = defineModel<number>('page', { required: true })
const emit = defineEmits<{ clear: []; retry: [] }>()

const shown = ref<VulnFinding | null>(null)
const detailsOpen = ref(false)

function show(finding: VulnFinding): void {
  shown.value = finding
  detailsOpen.value = true
}

const columns = computed<ListColumn[]>(() => [
  { key: 'id', label: t('security.vuln.finding.id') },
  { key: 'severity', label: t('security.vuln.finding.severity') },
  { key: 'package', label: t('artifact.layers.column.package'), grow: true },
  { key: 'fixed_in', label: t('security.vuln.finding.fixedIn'), dropOrder: 1 },
  { ...props.where, key: 'where' },
])

function severityOf(raw: string): Severity {
  const s = severityPriority(raw)
  return s === 'kev' || s === 'epss' ? 'none' : s
}
</script>
