<script setup>
import { computed, onUnmounted, ref } from 'vue'
import { elapsed, statusLabel } from './api'
import DecisionDetails from './DecisionDetails.vue'
import JsonPayload from './JsonPayload.vue'

const props = defineProps({
  row: { type: Object, required: true },
  outsideTimeline: Boolean,
  linkedTo: Object,
  permalink: { type: String, required: true },
})
defineEmits(['close'])
const span = computed(() => props.row.data)
const openFields = ref(new Set(['input', 'output', 'messages', 'instructions']))
const fields = {
  input: 'Input', output: 'Output', messages: 'Messages', instructions: 'Instructions',
  usage: 'Usage', attributes: 'Attributes', resource: 'Resource', scopeAttributes: 'Scope attributes',
  events: 'Events', links: 'Links', diagnostics: 'Diagnostics', raw: 'Stored span JSON',
}

const payload = field => field === 'raw' ? span.value : span.value[field]
const copied = ref('')
const copyError = ref('')
let resetCopy

async function copy(field) {
  clearTimeout(resetCopy)
  copied.value = ''
  copyError.value = ''
  try {
    await navigator.clipboard.writeText(JSON.stringify(payload(field), null, 2))
    copied.value = field
    resetCopy = setTimeout(() => { copied.value = '' }, 2000)
  } catch {
    copyError.value = field
  }
}

onUnmounted(() => clearTimeout(resetCopy))

function toggle(field, event) {
  if (event.target.open) openFields.value.add(field)
  else openFields.value.delete(field)
}
</script>

<template>
  <aside id="span-inspector" class="card span-inspector min-w-0" aria-label="Span details">
    <header class="flex items-start justify-between gap-2 border-b border-gray-200 p-4 dark:border-gray-700">
      <div class="min-w-0">
        <h2 class="field">Span details</h2>
        <p class="mt-1 break-words text-lg font-semibold">{{ span.name || span.id }}</p>
        <p class="mt-1 break-all font-mono text-xs text-gray-600 dark:text-gray-300">{{ span.id }}</p>
        <RouterLink :to="permalink" class="link mt-2 inline-block text-xs">Span permalink</RouterLink>
      </div>
      <button type="button" class="btn-secondary px-2.5 py-1" aria-label="Close span details" @click="$emit('close')">Close</button>
    </header>
    <div class="inspector-body space-y-3 overflow-auto p-4">
      <p class="text-sm">{{ span.operation || span.kind }} · {{ statusLabel(span.status) }} · {{ elapsed(span.start, span.end) }}</p>
      <p v-if="span.statusMessage" class="break-words text-sm">{{ span.statusMessage }}</p>
      <p v-if="span.partial || span.truncated" class="text-sm text-amber-700 dark:text-amber-300">Partial or truncated capture</p>
      <p v-if="outsideTimeline" class="text-sm">This span is outside the current timeline. <RouterLink :to="permalink" class="link">Open in trace</RouterLink></p>
      <p v-if="row.linkedModel" class="text-sm">Reported usage is counted on the linked proxy operation.</p>
      <p v-if="linkedTo" class="text-sm">Missing GenAI token counts can come from the <RouterLink :to="linkedTo" class="link">linked client span</RouterLink>.</p>
      <p v-if="row.conflictingExports" class="text-sm">Conflicting re-exports: {{ row.conflictingExports }}</p>
      <DecisionDetails v-if="span.operation === 'decision'" :span="span" />
      <template v-for="(label, field) in fields" :key="field">
        <details v-if="payload(field) != null" class="relative border-t border-gray-200 pt-3 dark:border-gray-700"
          :open="openFields.has(field)" @toggle="toggle(field, $event)">
          <summary class="cursor-pointer pr-24 text-sm font-medium">{{ label }}</summary>
          <template v-if="openFields.has(field)">
            <button type="button" class="btn-secondary absolute right-0 top-2 gap-1.5 px-2 py-1 text-xs"
              :aria-label="'Copy ' + label" @click="copy(field)">
              <svg aria-hidden="true" class="size-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
                <rect x="8" y="8" width="13" height="13" rx="2" />
                <path d="M15 5V4a2 2 0 0 0-2-2H4a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h1" />
              </svg>
              <span aria-live="polite">{{ copied === field ? 'Copied' : 'Copy' }}</span>
            </button>
            <p v-if="copyError === field" role="alert" class="mt-2 text-xs text-red-700 dark:text-red-300">
              Clipboard unavailable. Select and copy the JSON manually.
            </p>
            <JsonPayload :value="payload(field)" class="mt-2" />
          </template>
        </details>
      </template>
    </div>
  </aside>
</template>
