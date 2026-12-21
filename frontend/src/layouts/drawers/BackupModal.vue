<template>
  <Modal :open="visible" :title="$t('main.backup.title')" :width="480" @close="close">
    <div style="padding: 18px 20px;">
      <div style="display: flex; gap: 24px; flex-wrap: wrap; margin-bottom: 18px;">
        <CheckLabel v-model="exclStats" :label="$t('main.backup.exclStats')" />
        <CheckLabel v-model="exclChanges" :label="$t('main.backup.exclChanges')" />
      </div>
      <div style="display: flex; gap: 10px; flex-wrap: wrap;">
        <Btn variant="primary" style="flex: 1;" :disabled="busy" @click="backup"><Ico name="download" :size="15" /> {{ $t('main.backup.backup') }}</Btn>
        <Btn style="flex: 1;" :loading="busy" @click="restore"><Ico name="upload" :size="15" /> {{ $t('main.backup.restore') }}</Btn>
      </div>
      <template v-if="restoreState !== 'idle'">
        <hr class="form-divider" style="margin: 18px 0;" />
        <div v-if="busy" class="restore-note" style="color: var(--text-2);">
          {{ $t(restoreState === 'uploading' ? 'main.backup.uploading' : 'main.backup.restarting') }}
        </div>
        <div v-else-if="restoreState === 'timeout'" class="restore-note" :style="tone('--rose')">
          {{ $t('main.backup.notBack') }}
        </div>
        <template v-else>
          <div class="restore-note" :style="tone('--emerald')">{{ $t('main.backup.restored') }}</div>
          <div v-for="key in tlsCleared" :key="key" class="restore-note" :style="tone('--amber')" style="margin-top: 8px;">
            {{ $t(key) }}
          </div>
          <div v-if="removed.length" class="restore-note" :style="tone('--amber')" style="margin-top: 8px;">
            {{ $t('main.backup.removedHostOptions') }}
            <div v-for="(field, i) in removed" :key="i" class="mono">{{ field }}</div>
          </div>
          <div v-if="panelMoved" class="restore-note" :style="tone('--brand')" style="margin-top: 8px;">
            {{ $t('main.backup.moved', { url: panelTarget }) }}
          </div>
        </template>
        <Btn v-if="restoreState === 'ready' || restoreState === 'timeout'" variant="primary" style="width: 100%; margin-top: 12px;" @click="openPanel">
          {{ $t('main.backup.openPanel') }}
        </Btn>
      </template>
      <hr class="form-divider" style="margin: 18px 0;" />
      <Btn style="width: 100%;" :disabled="busy" @click="config"><Ico name="copy" :size="15" /> {{ $t('main.backup.sbConfig') }}</Btn>
    </div>
  </Modal>
</template>

<script lang="ts" setup>
import { computed, ref, watch } from 'vue'
import HttpUtils from '@/plugins/httputil'
import { panelURL, sleep, waitReachable, type ImportResult } from '@/plugins/panelRestart'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'
import Ico from '@/components/ui/Ico.vue'
import CheckLabel from '@/components/ui/CheckLabel.vue'

const props = defineProps<{ visible: boolean }>()
const emit = defineEmits<{ close: [] }>()

const exclStats = ref(true)
const exclChanges = ref(true)

// A restore walks through these, and the modal stays open to show them: it
// used to close at once and reload a second later, so nothing said whether the
// restore worked, and a backup that moved the panel reloaded an address
// nothing listened on any more (upstream #1374).
type RestoreState = 'idle' | 'uploading' | 'restarting' | 'ready' | 'timeout'
const restoreState = ref<RestoreState>('idle')
const busy = computed(() => restoreState.value === 'uploading' || restoreState.value === 'restarting')
// Where the panel answers after the restart: this page, or the address the
// backup's settings describe when they moved it.
const panelTarget = ref('')
const panelMoved = ref(false)
// One notice per server that lost HTTPS because the backup's certificate files
// cannot be loaded here.
const removed = ref<string[]>([])
const tlsCleared = ref<string[]>([])

const tone = (color: string) => ({
  color: `var(${color})`,
  background: `color-mix(in srgb, var(${color}) 10%, transparent)`,
  borderColor: `color-mix(in srgb, var(${color}) 26%, transparent)`,
})

watch(() => props.visible, (v) => {
  if (v) {
    exclStats.value = true
    exclChanges.value = true
    if (!busy.value) restoreState.value = 'idle'
  }
})

// Not while a restore is under way: the page has nothing else to show then,
// and the result is what the operator is waiting for.
const close = () => {
  if (!busy.value) emit('close')
}

const backup = () => {
  const exclude = [exclStats.value ? 'stats' : '', exclChanges.value ? 'changes' : ''].filter(Boolean)
  window.location.href = 'api/getdb' + (exclude.length > 0 ? '?exclude=' + exclude.join(',') : '')
}
const config = () => {
  window.location.href = 'api/singbox-config'
}
const restore = () => {
  const fileInput = document.createElement('input')
  fileInput.type = 'file'
  fileInput.accept = '.db'
  fileInput.addEventListener('change', async (event: Event) => {
    const inputElement = event.target as HTMLInputElement
    const dbFile = inputElement.files ? inputElement.files[0] : null
    if (!dbFile) return
    const formData = new FormData()
    formData.append('db', dbFile)
    restoreState.value = 'uploading'
    const uploadMsg = await HttpUtils.post('api/importdb', formData, {
      headers: { 'Content-Type': 'multipart/form-data' },
    })
    if (!uploadMsg.success) {
      // HttpUtils has already shown the server's reason.
      restoreState.value = 'idle'
      return
    }
    await followRestart(uploadMsg.obj as ImportResult | null)
  })
  fileInput.click()
}

const followRestart = async (result: ImportResult | null) => {
  removed.value = result?.removedHostOptions ?? []
  const cleared = result?.clearedTls ?? []
  tlsCleared.value = [
    ...(cleared.includes('webCertFile') ? ['main.backup.tlsClearedWeb'] : []),
    ...(cleared.includes('subCertFile') ? ['main.backup.tlsClearedSub'] : []),
  ]
  panelMoved.value = !!(result?.panelMoved && result.panel)
  panelTarget.value = panelMoved.value && result?.panel ? panelURL(result.panel) : window.location.href

  restoreState.value = 'restarting'
  // The restart begins as the answer goes out; a probe right away could still
  // reach the old server before it lets go of the port.
  await sleep(2000)
  if (!await waitReachable(panelTarget.value, 60000)) {
    restoreState.value = 'timeout'
    return
  }
  restoreState.value = 'ready'
  // Nothing to read: carry on to the panel, which asks for a login, since the
  // session key came with the backup.
  if (!panelMoved.value && tlsCleared.value.length === 0 && !removed.value.length) openPanel()
}

const openPanel = () => {
  window.location.replace(panelTarget.value)
}
</script>

<style scoped>
.restore-note {
  padding: 10px 12px;
  border-radius: 10px;
  border: 1px solid var(--line);
  font-size: 13px;
  line-height: 1.5;
  word-break: break-word;
}
</style>
