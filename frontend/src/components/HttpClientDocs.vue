<template>
  <a
    class="btn btn-subtle btn-sm"
    href="https://sing-box.sagernet.org/configuration/shared/http-client/"
    target="_blank"
    rel="noopener noreferrer"
    :title="$t('httpClient.title') + ' · sing-box'"
  >
    <Ico name="link" :size="14" /> sing-box
  </a>
</template>

<script setup lang="ts">
import Ico from '@/components/ui/Ico.vue'
</script>
