import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { Controller } from '../frontend/src/model.ts';

const id = '33333333-3333-4333-8333-333333333333';
const caps = ['workspace.read','inventory.read','state.read'];
const json = (value, status = 200) => new Response(JSON.stringify(value), {
  status, headers: {'Content-Type':'application/json'},
});

for (const { name, effective_capabilities } of [
  { name: 'authorized', effective_capabilities: caps },
  { name: 'missing workspace access', effective_capabilities: caps.slice(1) },
]) {
  await test(`Port label filtering sends the exact selection to the server and fences pagination with ${name}`, async () => {
    const portCalls = [];
    let expire = false;
    const api = new API(async (path) => {
      if (path === '/api/v1/session') return json({principal_id:id,effective_capabilities});
      if (path === '/api/v1/workspace') return json({candidate:null});
      if (path.startsWith('/api/v1/ports')) {
        const query = new URL(path, 'https://fixture.invalid').searchParams;
        portCalls.push(Object.fromEntries(query));
        if (expire && query.has('cursor')) return json({code:'CURSOR_EXPIRED'}, 410);
        return json({items:[],next_cursor:'native-sealed-cursor'});
      }
      return new Response('unavailable', {status:503});
    }, {getItem:() => null,setItem:() => {},removeItem:() => {}});
    const controller = new Controller(api, '/switching/ports');
    await controller.refresh();
    assert.deepEqual(portCalls, [{}]);
    await controller.setPortLabelFilter('机房 & 南');
    if (!effective_capabilities.includes('workspace.read')) {
      assert.deepEqual(portCalls, [{}]);
      assert.equal(controller.state.portLabelFilter, '');
      return;
    }
    assert.deepEqual(portCalls.at(-1), {user_label:'机房 & 南'});
    expire = true;
    await controller.page('native-sealed-cursor');
    assert.deepEqual(portCalls.at(-1), {cursor:'native-sealed-cursor',user_label:'机房 & 南'});
    assert.equal(controller.state.ports.error, 'CURSOR_EXPIRED');
    await controller.page();
    assert.deepEqual(portCalls.at(-1), {user_label:'机房 & 南'});
    await controller.setPortLabelFilter('');
    assert.deepEqual(portCalls.at(-1), {});
  });
}
