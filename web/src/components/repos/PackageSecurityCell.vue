<!--
SPDX-FileCopyrightText: The OpenArtifact Authors

SPDX-License-Identifier: AGPL-3.0-or-later
-->

<!-- Security of one row of a package or image list: its findings by severity, held or with secrets, flagged for either without saying which, clean, or not scanned. -->
<template>
  <span v-if="found.length > 0 || row.quarantined || row.secrets" class="flex flex-wrap items-center gap-x-3 gap-y-0.5">
    <span v-if="row.quarantined" class="text-xs font-medium text-danger">{{ t('artifact.badge.quarantined') }}</span>
    <SeverityBadge v-for="s in found" :key="s" :severity="s" :count="row.security[s]" />
    <span v-if="row.secrets" class="text-xs font-medium text-danger">{{ tpn('rl.security.secrets', row.secrets) }}</span>
  </span>
  <span v-else-if="row.flagged" class="text-xs font-medium text-warning">{{ t('rl.security.flagged') }}</span>
  <span v-else-if="row.scanned_at" class="inline-flex items-center gap-1.5 text-xs font-medium text-success">
    <CheckCircleIcon class="h-3.5 w-3.5" aria-hidden="true" />{{ t('rl.security.clean') }}
  </span>
  <span v-else class="whitespace-nowrap text-xs text-muted">{{ t('rl.security.unscanned') }}</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { CheckCircleIcon } from '@heroicons/vue/20/solid'
import SeverityBadge from '../ui/SeverityBadge.vue'
import type { PackageGroup } from '../../api/repositories'
import { t, tpn } from '../../i18n'

const props = defineProps<{ row: Pick<PackageGroup, 'security' | 'scanned_at'> & { flagged?: boolean; secrets?: number; quarantined?: boolean } }>()

const SEVERITIES = ['critical', 'high', 'medium', 'low'] as const
const found = computed(() => SEVERITIES.filter((s) => props.row.security[s] > 0))
</script>
