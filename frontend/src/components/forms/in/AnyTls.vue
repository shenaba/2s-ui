<template>
  <div>
    <SectionLabel v-if="direction != 'out_json'" style="margin-bottom: 12px;">AnyTls</SectionLabel>
    <!-- Inbound -->
    <template v-if="direction == 'in'">
      <Field label="Padding scheme">
        <textarea
          class="input mono"
          rows="9"
          v-model="padding_scheme"
          :placeholder="DefaultPaddingScheme.join('\n')"
        ></textarea>
        <Segmented
          :model-value="schemeMode"
          :options="schemeOptions"
          style="align-self: flex-start;"
          @update:model-value="pickScheme"
        />
      </Field>
    </template>
    <!-- client side (out_json) -->
    <template v-else>
      <div class="grid2">
        <Field :label="$t('types.anytls.idleInterval') + ' (' + $t('date.s') + ')'">
          <input class="input mono" type="number" min="0" v-model.number="idleInterval" />
        </Field>
        <Field :label="$t('types.anytls.idleTimeout') + ' (' + $t('date.s') + ')'">
          <input class="input mono" type="number" min="0" v-model.number="idleTimeout" />
        </Field>
      </div>
      <Field :label="$t('types.anytls.minIdle')">
        <input class="input mono" type="number" min="0" v-model.number="minIdle" />
      </Field>
    </template>
  </div>
</template>

<script lang="ts" setup>
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Field from '@/components/ui/Field.vue'
import SectionLabel from '@/components/ui/SectionLabel.vue'
import Segmented from '@/components/ui/Segmented.vue'
import { DefaultPaddingScheme, generatePaddingScheme, paddingSchemeMode } from '@/plugins/paddingScheme'

const props = defineProps<{ data: any; direction?: string }>()

const padding_scheme = computed({
  get: (): string => (props.data.padding_scheme?.length > 0 ? props.data.padding_scheme.join('\n') : ''),
  set: (v: string) => { props.data.padding_scheme = v.length > 0 ? v.split('\n') : undefined },
})

const { t } = useI18n({ useScope: 'global' })

// The switch under the scheme. Its state is read from the text: an empty
// field -- the core default, which keeps following the library -- and the
// library scheme itself read as Default, a scheme in the generator's shape as
// Random, anything else as Custom (written or edited by hand). Default clears
// the field rather than freezing today's library scheme into the config;
// Random rolls a fresh scheme, so every installation need not share the
// library's packet-size fingerprint. Custom is a state, not an action: it is
// shown only while it holds, and picking it changes nothing. The textarea
// stays editable either way.
const schemeMode = computed(() => paddingSchemeMode(props.data.padding_scheme))
const schemeOptions = computed((): [string, string][] => {
  const opts: [string, string][] = [
    ['default', t('types.anytls.paddingDefault')],
    ['random', t('types.anytls.paddingRandom')],
  ]
  if (schemeMode.value === 'custom') opts.push(['custom', t('types.anytls.paddingCustom')])
  return opts
})
const pickScheme = (mode: string | number) => {
  if (mode === 'default') props.data.padding_scheme = undefined
  // Random again rerolls: the button is how a fresh scheme is drawn.
  else if (mode === 'random') props.data.padding_scheme = generatePaddingScheme()
}

const idleInterval = computed({
  get: (): number =>
    props.data.idle_session_check_interval?.length > 0
      ? parseInt(props.data.idle_session_check_interval.replace('s', ''))
      : 30,
  set: (v: number) => { props.data.idle_session_check_interval = v && v >= 0 ? `${v}s` : undefined },
})

const idleTimeout = computed({
  get: (): number =>
    props.data.idle_session_timeout?.length > 0
      ? parseInt(props.data.idle_session_timeout.replace('s', ''))
      : 30,
  set: (v: number) => { props.data.idle_session_timeout = v && v >= 0 ? `${v}s` : undefined },
})

const minIdle = computed({
  get: (): number => (props.data.min_idle_session != undefined ? props.data.min_idle_session : 0),
  set: (v: number) => { props.data.min_idle_session = v > 0 ? v : undefined },
})
</script>
