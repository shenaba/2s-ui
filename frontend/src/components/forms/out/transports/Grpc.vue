<template>
  <!-- Service name on its own row so the two timeouts stay paired; one grid2
       for all three leaves Ping Timeout orphaned on a half row. -->
  <Field :label="$t('transport.grpcServiceName')">
    <input
      class="input mono"
      v-model="transport.service_name"
      :style="hasSlash ? { borderColor: 'var(--amber)' } : undefined"
    />
    <span v-if="hasSlash" style="font-size: 11px; color: var(--amber);">{{ $t('transport.grpcServiceNameSlash') }}</span>
  </Field>
  <div class="grid2">
    <Field :label="$t('transport.idleTimeout') + ' (' + $t('date.s') + ')'">
      <input class="input mono" type="number" min="1" v-model.number="idleTimeout" />
    </Field>
    <Field :label="$t('transport.pingTimeout') + ' (' + $t('date.s') + ')'">
      <input class="input mono" type="number" min="1" v-model.number="pingTimeout" />
    </Field>
  </div>
  <div style="margin-bottom: 14px;">
    <SwitchLabel v-model="permitWithoutStream" :label="$t('transport.grpcPws')" />
  </div>
</template>

<script lang="ts" setup>
import { computed } from 'vue'
import { gRPC } from '@/types/transport'
import Field from '@/components/ui/Field.vue'
import SwitchLabel from '@/components/ui/SwitchLabel.vue'

const props = defineProps<{ transport: any }>()

const grpc = computed((): gRPC => props.transport ?? {})

// Clients build the gRPC path from a name with "/" in different ways: the lite
// sing-box client escapes it, Xray reads a leading "/" as a custom path. Only
// another full-gRPC sing-box, such as another panel, matches this server
// (alireza0/s-ui#1371). A warning, not a refusal: that pairing does work.
const hasSlash = computed(() => (grpc.value.service_name ?? '').includes('/'))

const permitWithoutStream = computed({
  get: () => props.transport.permit_without_stream ?? false,
  set: (v: boolean) => { props.transport.permit_without_stream = v },
})
const idleTimeout = computed({
  get: () => grpc.value.idle_timeout ? parseInt(grpc.value.idle_timeout.replace('s', '')) : '',
  set: (v: number) => { props.transport.idle_timeout = v ? v + 's' : '' },
})
const pingTimeout = computed({
  get: () => grpc.value.ping_timeout ? parseInt(grpc.value.ping_timeout.replace('s', '')) : '',
  set: (v: number) => { props.transport.ping_timeout = v ? v + 's' : '' },
})
</script>
