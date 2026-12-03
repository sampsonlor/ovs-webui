<script lang="ts">
  let { value, neutral = false, text }: { value: string | null | undefined; neutral?: boolean; text?: string } = $props();
  const green = [
    'ready',
    'fresh',
    'passed',
    'applied',
    'confirmed',
    'healthy',
    'succeeded',
    'complete',
  ];
  const red = [
    'failed',
    'conflict',
    'rollback-conflict',
    'unavailable',
    'denied',
    'blocked',
  ];
</script>

<span
  class="badge"
  data-tone={neutral ? 'neutral' : green.includes(value ?? '')
    ? 'good'
    : red.includes(value ?? '')
      ? 'bad'
      : 'neutral'}>{text ?? value ?? 'Unknown'}</span
>
