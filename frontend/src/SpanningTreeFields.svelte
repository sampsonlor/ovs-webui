<script lang="ts">
  import type { InventoryField } from '../../clients/typescript/public-v1.generated';
  import { label, type Locale } from './preferences';
  import { observationStatus } from './visibility-observation';
  import { treeAvailability, treeFieldName, treeFieldValue, treeNativeValue } from './spanning-tree-observation';
  let { fields, expert, locale, runtime = false }: { fields: Record<string, InventoryField>; expert: boolean; locale: Locale; runtime?: boolean } = $props();
</script>

<dl class="tree-fields">
  {#each Object.entries(fields) as [name, field]}
    <dt title={name}>{treeFieldName(locale, name)}</dt>
    <dd>
      <strong title={treeNativeValue(field)}>{treeFieldValue(locale, name, field)}</strong>
      {#if expert}<small>{treeAvailability(locale, field.availability)} · {field.source.authority} · {observationStatus('observation', field.source.freshness, locale)}{#if field.reason} · {field.reason}{/if}</small>{/if}
    </dd>
  {/each}
</dl>
{#if runtime}<p class="muted">{label(locale, 'A reported state or role is an OVS observation. Missing values remain Unknown; this does not prove packet forwarding or convergence.', '状态和角色来自 OVS 观测。缺失值显示为未知。请另行验证数据包转发和网络收敛。')}</p>{/if}

<style>
  .tree-fields dd { overflow-wrap: anywhere; }
  small { display: block; font-size: .78rem; font-weight: normal; color: var(--muted); margin-top: .2rem; }
</style>
