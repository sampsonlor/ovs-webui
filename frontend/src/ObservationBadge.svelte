<script lang="ts">
  import type { Locale } from './preferences';
  import { observationStatus } from './visibility-observation';

  let { value, locale, neighbor = false, evidence = false }: {
    value: string | null | undefined;
    locale: Locale;
    neighbor?: boolean;
    evidence?: boolean;
  } = $props();
  const kind = $derived(neighbor ? 'neighbor' : evidence ? 'evidence' : 'observation');
  const tone = $derived(kind !== 'observation' ? 'neutral'
    : value === 'fresh' || value === 'complete' ? 'good'
      : value === 'unavailable' ? 'bad' : 'neutral');
</script>

<span class="badge" data-tone={tone} data-state={value} title={value ?? undefined}>
  {observationStatus(kind, value, locale)}
</span>
