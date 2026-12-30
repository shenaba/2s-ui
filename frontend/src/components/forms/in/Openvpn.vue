<template>
  <div>
    <SectionLabel style="margin-bottom: 12px;">OpenVPN</SectionLabel>
    <Field :label="$t('types.openvpn.description')">
      <input
        class="input"
        v-model="data.description"
        :placeholder="$t('types.openvpn.descriptionPlaceholder')"
      />
    </Field>
    <div class="grid2">
      <Field :label="$t('types.openvpn.proto')">
        <Select class="mono" v-model="data.proto">
          <option value="udp">udp</option>
          <option value="tcp">tcp</option>
        </Select>
      </Field>
      <Field :label="$t('types.openvpn.cipher')">
        <input class="input mono" v-model="data.cipher" />
      </Field>
    </div>
    <div class="grid2">
      <Field :label="$t('types.openvpn.auth')">
        <input class="input mono" v-model="data.auth" />
      </Field>
      <Field :label="$t('types.openvpn.pool')">
        <input class="input mono" v-model="data.pool" />
      </Field>
    </div>
    <Field :label="$t('types.openvpn.maxClients')">
      <input class="input mono" type="number" min="0" v-model.number="max_clients" />
    </Field>
    <p class="hint">{{ $t('types.openvpn.hint') }}</p>
  </div>
</template>

<script lang="ts" setup>
import { computed } from 'vue'
import Field from '@/components/ui/Field.vue'
import SectionLabel from '@/components/ui/SectionLabel.vue'
import Select from '@/components/ui/Select.vue'

const props = defineProps<{ data: any }>()

const max_clients = computed({
  get: (): any => (props.data.max_clients ? props.data.max_clients : 0),
  set: (v: any) => {
    props.data.max_clients = !v || v < 0 ? 0 : parseInt(v)
  },
})
</script>

<style scoped>
.hint {
  font-size: 12px;
  color: var(--text-3);
  margin-top: 10px;
  line-height: 1.6;
}
</style>
