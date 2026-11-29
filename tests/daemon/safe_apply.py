"""Safe Apply acceptance on a real Linux VM, kernel OVS and management VLAN.

Called only by the ephemeral inventory fixture. All interfaces, namespaces,
units, accounts, addresses and credentials are synthetic and removed afterward.
"""
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
import subprocess
import time
import uuid
import urllib.parse

from authentication import request_id, run


def verify_safe_apply(call, get, login, vsctl, units, manager_db, web_db,
                      eventually, fixture, runtime_config, cert, https_port, exercise=None,
                      checkpoint_binary=None):
    suffix = uuid.uuid4().hex[:7]
    bridge, port, peer, namespace = 'bs' + suffix, 'ps' + suffix, 'cs' + suffix, 'safe-' + suffix
    checkpoint_port = 'cp' + suffix
    restored_port = 'rp' + suffix
    network = f'198.18.{20 + int(suffix[:2], 16) % 200}'
    host_ip, client_ip = network + '.1', network + '.2'
    notes, metrics = [], {}
    listener = None
    original_unit = (Path('/etc/systemd/system') / units['mgrd']).read_text()
    original_config = runtime_config.read_text()

    def ready():
        code, value, _ = call('/inventory')
        return code == 200 and value['availability'] == 'complete'

    def durable(transaction_id):
        db = sqlite3.connect('file:' + str(manager_db) + '?mode=ro', uri=True)
        try:
            row = db.execute('SELECT document FROM safe_applies WHERE id=?', (transaction_id,)).fetchone()
            return json.loads(row[0]) if row else None
        finally:
            db.close()

    def client_connected():
        result = subprocess.run(['ip', 'netns', 'exec', namespace, 'curl', '--silent', '--noproxy', '*',
                                 '--max-time', '2', '--cacert', str(cert), '--connect-to',
                                 f'127.0.0.1:{https_port}:{host_ip}:{https_port}',
                                 f'https://127.0.0.1:{https_port}/api/v1/runtime'],
                                capture_output=True, text=True, timeout=4)
        return result.returncode == 0 and 'configuration_ready' in result.stdout

    def stage(name, tag):
        draft = get('/candidate')
        epochs = get('/session')['request_epochs']
        if draft['intents']:
            code, _, _ = call('/candidate', 'PATCH', {'request_id': request_id(), 'operation': 'discard'},
                              extra_headers={'If-Match': '"' + draft['revision'] + '"', 'X-OVS-Request-Epoch': epochs['workspace']})
            assert code == 200
            draft = get('/candidate')
        target = next(p for p in get('/ports?' + urllib.parse.urlencode({'filter': name}))['items'] if p['name'] == name)
        binding = {k: target[k] for k in ('management_id', 'ovs_uuid', 'instance_generation')}
        binding['table'] = 'Port'
        body = {'request_id': request_id(), 'operation': 'stage', 'intents': [{
            'intent_id': str(uuid.uuid4()), 'operation': 'port.vlan.set', 'object': binding,
            'value': {'vlan_mode': 'access', 'tag': tag, 'trunks': [], 'cvlans': []}}]}
        code, draft, _ = call('/candidate', 'PATCH', body,
                             extra_headers={'If-Match': '"' + draft['revision'] + '"', 'X-OVS-Request-Epoch': epochs['workspace']})
        assert code == 200, (code, draft)
        code, accepted, _ = call('/validations', 'POST', {'request_id': request_id(), 'candidate_id': draft['id'], 'candidate_revision': draft['revision']})
        assert code == 202, (code, accepted)
        validation = get('/validations/' + accepted['resource_ref']['id'])
        assert validation['usable'] and validation['execution_ready'], validation
        body = {'request_id': request_id(), 'candidate_id': draft['id'], 'candidate_revision': draft['revision'],
                'validation_id': validation['id'], 'mode': 'safe-apply', 'reason': 'synthetic VM recovery acceptance'}
        code, accepted, _ = call('/transactions', 'POST', body)
        assert code == 202, (code, accepted)
        return accepted['resource_ref']['id'], body

    def awaiting(transaction_id):
        return eventually(lambda: (v if (v := get('/transactions/' + transaction_id))['safe_apply'] == 'awaiting-confirmation' else None))

    def decide(transaction_id, action, expected=202):
        state = get('/transactions/' + transaction_id)
        body = {'request_id': request_id(), 'decision': action, 'expected_sequence': state['sequence']}
        code, result, _ = call('/transactions/' + transaction_id + '/decisions', 'POST', body)
        assert code == expected, (code, result)
        return body

    def confirmed_vlan_checkpoint(target, restore_target):
        assert target['kind'] == 'single' and not target['local_port']
        ref, = target['interface_refs']
        member = get('/interfaces/' + ref['id'])
        generation = target['instance_generation']
        assert member['name'] == checkpoint_port and member['instance_generation'] == generation
        assert member['port_ref']['id'] == target['management_id']
        assert member['ovs_uuid'] == vsctl('get', 'Interface', checkpoint_port, '_uuid').strip()
        ifindex = Path('/sys/class/net') / checkpoint_port / 'ifindex'
        eventually(lambda: int(ifindex.read_text()) > 0)
        assert int(vsctl('get', 'Port', checkpoint_port, 'tag')) == 10
        previous_next_cfg = int(vsctl('get', 'Open_vSwitch', '.', 'next_cfg'))

        txn, _ = stage(checkpoint_port, 27)
        assert awaiting(txn)['applied_outcome'] == 'applied'
        decide(txn, 'confirm')
        confirmed = get('/transactions/' + txn)
        assert confirmed['safe_apply'] == 'confirmed' and confirmed['instance_generation'] == generation
        assert int(vsctl('get', 'Port', checkpoint_port, 'tag')) == 27
        assert call('/checkpoints', anonymous=True)[0] == 401
        checkpoint_list = get('/checkpoints?limit=1')
        assert checkpoint_list['snapshot_id'] == txn and checkpoint_list['instance_generation'] == generation
        assert checkpoint_list['next_cursor'] is None and not checkpoint_list['truncated']
        listed, = checkpoint_list['items']
        checkpoint = get('/checkpoints/' + txn)
        assert checkpoint == listed
        assert set(checkpoint) == {'id', 'resource_kind', 'state', 'sequence', 'instance_generation', 'allowed_actions',
                                   'sha256', 'scope', 'source', 'port_ref', 'interface_ref'}
        assert (checkpoint['id'], checkpoint['state'], checkpoint['scope'], checkpoint['allowed_actions']) == (
            txn, 'confirmed', 'standalone-internal', [])
        assert checkpoint['port_ref'] == {'kind': 'port', 'id': target['management_id']}
        assert checkpoint['interface_ref'] == {'kind': 'interface', 'id': member['management_id']}
        assert call('/checkpoints/' + str(uuid.uuid4()))[0] == 404
        eventually(client_connected)
        native_before = vsctl('--format=json', '--columns=_uuid,interfaces,vlan_mode,tag,trunks,external_ids',
                              'list', 'Port', checkpoint_port)
        next_cfg_before = vsctl('get', 'Open_vSwitch', '.', 'next_cfg')
        assert int(next_cfg_before) > previous_next_cfg

        root = fixture / 'vlan-checkpoint'
        root.mkdir(mode=0o700)
        shared = ('--checkpoint-root', str(root), '--checkpoint-generation', generation)
        publish = (checkpoint_binary, '--publish-vlan-checkpoint', txn, '--database', str(manager_db), *shared)
        verify = (checkpoint_binary, '--verify-vlan-checkpoint', txn, *shared)
        locked = run(*publish, check=False)
        assert locked.returncode == 1 and 'CHECKPOINT_EVIDENCE_UNAVAILABLE' in locked.stderr
        assert not list(root.iterdir()), 'publication changed the destination despite the Manager owner lock'

        run('systemctl', 'stop', units['mgrd'])
        assert run('systemctl', 'show', '--property=MainPID', '--value', units['mgrd']).stdout.strip() == '0'
        for suffix in ('-wal', '-shm', '-journal'):
            assert not Path(str(manager_db) + suffix).exists(), 'Manager did not close its SQLite image'
        with manager_db.open('rb') as image:
            database_sha256 = hashlib.file_digest(image, 'sha256').hexdigest()
        published = json.loads(run(*publish).stdout)
        assert published['sha256'] == checkpoint['sha256']
        manifest, recovery = published['manifest'], published['recovery']
        assert manifest['transaction_id'] == txn and manifest['instance_generation'] == generation
        assert manifest['evidence_scope'] == 'confirmed-manager-transaction' and manifest['confirmed_at']
        assert re.fullmatch(r'[0-9a-f]{64}', published['sha256'])
        assert recovery['format'] == 'ovs-webui.port-vlan.v1' and recovery['instance_generation'] == generation
        keys = ('management_id', 'ovs_uuid', 'instance_generation')
        assert recovery['ports'] == [{
            'binding': {**{key: target[key] for key in keys}, 'table': 'Port'},
            'member': {**{key: member[key] for key in keys}, 'table': 'Interface'},
            'shape': 'standalone-internal', 'vlan': {'vlan_mode': 'access', 'tag': [27], 'trunks': []},
        }]

        hidden = manager_db.with_name('hidden-confirmed-source.db')
        assert not hidden.exists()
        manager_db.rename(hidden)
        try:
            assert not manager_db.exists()
            assert json.loads(run(*verify).stdout) == published
            wrong = run(checkpoint_binary, '--verify-vlan-checkpoint', str(uuid.uuid4()), *shared, check=False)
            assert wrong.returncode == 1 and 'CHECKPOINT_EVIDENCE_UNAVAILABLE' in wrong.stderr
        finally:
            hidden.rename(manager_db)
        with manager_db.open('rb') as image:
            assert hashlib.file_digest(image, 'sha256').hexdigest() == database_sha256
        assert vsctl('--format=json', '--columns=_uuid,interfaces,vlan_mode,tag,trunks,external_ids',
                     'list', 'Port', checkpoint_port) == native_before
        assert vsctl('get', 'Open_vSwitch', '.', 'next_cfg') == next_cfg_before
        run('systemctl', 'start', units['mgrd'])
        eventually(ready)
        assert get('/transactions/' + txn)['safe_apply'] == 'confirmed'
        eventually(client_connected)
        restored_ref, = restore_target['interface_refs']
        assert restored_ref != checkpoint['interface_ref']
        assert restore_target['instance_generation'] == generation
        assert get('/interfaces/' + restored_ref['id'])['name'] == restored_port
        restore_read = ('--format=json', '--columns=_uuid,interfaces,vlan_mode,tag,trunks,external_ids',
                        'list', 'Port', restored_port)
        restore_native_before = vsctl(*restore_read)
        assert int(vsctl('get', 'Port', restored_port, 'tag')) == 10
        assert vsctl('get', 'Open_vSwitch', '.', 'next_cfg') == next_cfg_before
        draft = get('/candidate')
        assert not draft['intents']
        epochs = get('/session')['request_epochs']
        headers = {'If-Match': '"' + draft['revision'] + '"', 'X-OVS-Request-Epoch': epochs['workspace']}
        path = '/checkpoints/restore-to-candidate'
        body = {'request_id': request_id(), 'checkpoint_id': txn, 'checkpoint_sha256': checkpoint['sha256'],
                'expected_generation': generation, 'mapping': {'source_id': target['management_id'],
                'destination_id': restore_target['management_id'], 'destination_member_id': restored_ref['id']}}
        for rejected, reason in (({**body, 'checkpoint_sha256': '0' * 64}, 'CHECKPOINT_REVIEW_CHANGED'),
                                 ({**body, 'checkpoint_id': str(uuid.uuid4())}, 'CHECKPOINT_REVIEW_CHANGED'),
                                 ({**body, 'mapping': {**body['mapping'], 'destination_member_id': ref['id']}},
                                  'CONFIG_DESTINATION_MEMBER_CHANGED')):
            rejected['request_id'] = request_id()
            code, problem, _ = call(path, 'POST', rejected, extra_headers=headers)
            assert code == 409 and problem['code'] == reason and problem['command_effect'] == 'not-started', (code, problem)
            unchanged = get('/candidate')
            assert (unchanged['id'], unchanged['revision'], unchanged['intents']) == (draft['id'], draft['revision'], [])
        code, restored, _ = call(path, 'POST', body, extra_headers=headers)
        assert code == 200 and restored['id'] == draft['id'] and restored['revision'] != draft['revision'], (code, restored)
        intent, = restored['intents']
        assert intent['operation'] == 'port.vlan.set'
        assert intent['object'] == {**{key: restore_target[key] for key in keys}, 'table': 'Port'}
        assert intent['before']['tag'] == 10 and intent['value']['tag'] == 27, intent
        code, replay, response_headers = call(path, 'POST', body, extra_headers=headers)
        assert code == 200 and replay == restored and response_headers['Idempotency-Replayed'] == 'true'
        receipt = get('/requests/' + body['request_id'] + '?domain=workspace&epoch=' + epochs['workspace'])
        assert (receipt['request_id'], receipt['request_domain'], receipt['request_epoch']) == (
            body['request_id'], 'workspace', epochs['workspace'])
        assert receipt['resource_ref'] == {'kind': 'candidate', 'id': draft['id']}
        code, accepted, _ = call('/validations', 'POST', {'request_id': request_id(),
                                 'candidate_id': restored['id'], 'candidate_revision': restored['revision']})
        assert code == 202, (code, accepted)
        validation = get('/validations/' + accepted['resource_ref']['id'])
        assert validation['usable'], validation
        assert vsctl(*restore_read) == restore_native_before
        assert vsctl('get', 'Open_vSwitch', '.', 'next_cfg') == next_cfg_before
        return {'transaction_id': txn, 'generation': generation, 'port_id': target['management_id'],
                'interface_id': member['management_id'], 'sha256': published['sha256'],
                'manager_lock_rejected': True, 'verified_without_source': True, 'native_tag': 27,
                'restore_candidate': restored['id'], 'restore_destination': restore_target['management_id'],
                'restore_validation': validation['id'], 'restore_replay': True, 'restore_native_unchanged': True}

    try:
        # Failure is a failed VM acceptance, not a skip or a dummy fallback.
        run('modprobe', 'openvswitch')
        run('ip', 'netns', 'add', namespace)
        run('ip', 'link', 'add', port, 'type', 'veth', 'peer', 'name', peer)
        run('ip', 'link', 'set', peer, 'netns', namespace)
        run('ip', 'netns', 'exec', namespace, 'ip', 'link', 'set', 'lo', 'up')
        run('ip', 'netns', 'exec', namespace, 'ip', 'addr', 'add', client_ip + '/24', 'dev', peer)
        run('ip', 'netns', 'exec', namespace, 'ip', 'link', 'set', peer, 'up')
        vsctl('add-br', bridge, '--', 'set', 'Bridge', bridge, 'datapath_type=system',
              '--', 'set', 'Port', bridge, 'vlan_mode=access', 'tag=10',
              '--', 'add-port', bridge, port, '--', 'set', 'Port', port, 'vlan_mode=access', 'tag=10')
        run('ip', 'addr', 'add', host_ip + '/24', 'dev', bridge)
        run('ip', 'link', 'set', bridge, 'up')
        run('ip', 'link', 'set', port, 'up')
        server = "import socket,sys; s=socket.socket(); s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1); s.bind((sys.argv[1],18080)); s.listen(16)\nwhile True:\n c,_=s.accept(); c.close()"
        listener = subprocess.Popen(['ip', 'netns', 'exec', namespace, 'python3', '-u', '-c', server, client_ip],
                                    stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        def has_management_port():
            page = get('/ports?' + urllib.parse.urlencode({'filter': port}))
            return page if any(p['name'] == port for p in page['items']) else None
        page = eventually(has_management_port)
        by_name = {p['name']: p for p in page['items']}
        original = next(p for p in get('/ports?filter=inv-p1')['items'] if p['name'] == 'inv-p1')
        ids = ','.join((original['management_id'], by_name[port]['management_id']))
        if checkpoint_binary is not None:
            def checkpoint_fixture_port(name):
                vsctl('add-port', bridge, name, '--', 'set', 'Interface', name, 'type=internal',
                      '--', 'set', 'Port', name, 'vlan_mode=access', 'tag=10', 'external_ids:checkpoint-sentinel=preserve')
                return eventually(lambda: next((p for p in get('/ports?filter=' + name)['items'] if p['name'] == name), None))
            checkpoint_target = checkpoint_fixture_port(checkpoint_port)
            restore_target = checkpoint_fixture_port(restored_port)
            ids += ',' + checkpoint_target['management_id'] + ',' + restore_target['management_id']
        unit_path = Path('/etc/systemd/system') / units['mgrd']
        text = re.sub(r'--local-vlan-ports=\S+', '--local-vlan-ports=' + ids, original_unit)
        text = text.replace('--database=${MANAGER_DATABASE}', '--database=${MANAGER_DATABASE}' +
                            f' --safe-apply-probe-address={client_ip}:18080 --safe-apply-probe-interface={bridge}')
        if exercise is not None:
            vsctl('add-br', 'br-ui-parent', '--', 'set', 'Bridge', 'br-ui-parent', 'datapath_type=system')
            parent = eventually(lambda: next((b for b in get('/bridges?filter=br-ui-parent')['items'] if b['name'] == 'br-ui-parent'), None))
            vsctl('add-port', 'br-ui-parent', 'pi-ui-mtu', '--', 'set', 'Interface', 'pi-ui-mtu', 'type=internal', 'mtu_request=1500', 'external_ids:synthetic-mtu=keep')
            vsctl('add-port', 'br-ui-parent', 'pi-ui-mtu-peer', '--', 'set', 'Interface', 'pi-ui-mtu-peer', 'type=internal', 'mtu_request=1800')
            vsctl('add-br', 'br-ui-police', '--', 'set', 'Bridge', 'br-ui-police', 'datapath_type=system', '--', 'add-port', 'br-ui-police', 'pi-ui-police', '--', 'set', 'Interface', 'pi-ui-police', 'type=internal')
            policing_interface = eventually(lambda: next((i for i in get('/interfaces?filter=pi-ui-police')['items'] if i['name'] == 'pi-ui-police'), None))
            text = text.replace('--database=${MANAGER_DATABASE}', '--database=${MANAGER_DATABASE} --local-policing-interfaces=' + policing_interface['management_id'])
            mtu_interface = eventually(lambda: next((i for i in get('/interfaces?filter=pi-ui-mtu')['items'] if i['name'] == 'pi-ui-mtu'), None))
            text = text.replace('--database=${MANAGER_DATABASE}', '--database=${MANAGER_DATABASE} --local-mtu-interfaces=' + mtu_interface['management_id'])
            text = text.replace('--database=${MANAGER_DATABASE}', '--database=${MANAGER_DATABASE} --local-internal-port-targets=' + parent['management_id'] + ':pi-ui-create,' + parent['management_id'] + ':pi-ui-delete --local-internal-port-delete-targets=' + parent['management_id'] + ':pi-ui-delete')
            text = text.replace('--database=${MANAGER_DATABASE}', '--database=${MANAGER_DATABASE} --local-bridge-create-names=br-ui-create,br-ui-delete --local-bridge-delete-names=br-ui-delete')
            vsctl('add-br','br-ui-top','--','set','Bridge','br-ui-top','datapath_type=system','--','add-br','br-ui-top-dst','--','set','Bridge','br-ui-top-dst','datapath_type=system')
            for topology_name in ('ti-ui-a','ti-ui-b'):
                vsctl('add-port','br-ui-top',topology_name,'--','set','Interface',topology_name,'type=internal')
            topology_names={'br-ui-top','br-ui-top-dst','ti-ui-a','ti-ui-b'}
            topology_nodes=eventually(lambda: (v if len(v:=[n for n in get('/inventory/topology')['nodes'] if n['name'] in topology_names])==10 else None))
            topology_ids=','.join(n['binding']['management_id'] for n in topology_nodes)
            topology_bridge=next(n['binding']['management_id'] for n in topology_nodes if n['binding']['table']=='Bridge' and n['name']=='br-ui-top')
            text = text.replace('--database=${MANAGER_DATABASE}', '--database=${MANAGER_DATABASE} --local-topology-objects='+topology_ids+' --local-topology-create-targets='+topology_bridge+':ti-ui-new')
        unit_path.write_text(text)
        runtime_config.write_text(original_config.replace(f'HTTPS_LISTEN=127.0.0.1:{https_port}', f'HTTPS_LISTEN=0.0.0.0:{https_port}'))
        run('systemctl', 'daemon-reload')
        run('systemctl', 'reset-failed', units['mgrd'])
        run('systemctl', 'restart', units['mgrd'], units['webd'])
        eventually(ready)
        eventually(client_connected)
        assert listener.poll() is None
        metrics['kernel_datapath'] = vsctl('get', 'Bridge', bridge, 'datapath_type').strip()
        metrics['virtualization'] = run('systemd-detect-virt', check=False).stdout.strip()

        if exercise is not None:
            return exercise(metrics)

        if checkpoint_binary is not None:
            metrics['native_vlan_checkpoint'] = confirmed_vlan_checkpoint(checkpoint_target, restore_target)
            notes.append('kernel OVS access VLAN confirmed through Safe Apply, owner-locked checkpoint verified offline, and reviewed restore saved as a Candidate without changing native rows')

        normal, original_request = stage('inv-p1', 40)
        current = awaiting(normal)
        assert current['applied_outcome'] == 'applied' and current['health'] == 'healthy'
        decision = decide(normal, 'confirm')
        assert get('/transactions/' + normal)['safe_apply'] == 'confirmed'
        assert get('/candidate')['intents'] == []
        code, replay, headers = call('/transactions', 'POST', original_request)
        assert code == 202 and headers['Idempotency-Replayed'] == 'true' and replay['resource_ref']['id'] == normal
        code, _, headers = call('/transactions/' + normal + '/decisions', 'POST', decision)
        assert code == 202 and headers['Idempotency-Replayed'] == 'true'
        notes.append('real HTTPS/CSRF/Unix IPC admission, Applied, interface-bound TCP reachability, explicit confirmation, consumed workspace and replay without a second native write')

        prior_pid = run('systemctl', 'show', '--property=MainPID', '--value', units['mgrd']).stdout.strip()
        run('systemctl', 'kill', '--signal=SIGSTOP', units['mgrd'])
        eventually(lambda: (pid := run('systemctl', 'show', '--property=MainPID', '--value', units['mgrd']).stdout.strip()) not in ('0', prior_pid), timeout=20)
        eventually(ready)
        notes.append('stopping the actual manager safety loop suppresses systemd heartbeat and causes bounded supervisor restart; HTTP timers do not fake watchdog progress')

        # Wait the REAL 120-second production deadline; no accelerated clock.
        timed, _ = stage('inv-p1', 41)
        before = awaiting(timed)['confirmation_deadline']
        run('systemctl', 'stop', units['webd'])
        run('systemctl', 'kill', '--signal=SIGKILL', units['mgrd'])
        eventually(lambda: durable(timed)['state'] == 'rolled-back', timeout=145)
        recovered = durable(timed)
        assert recovered['confirmation']['deadline_wall'] == before
        assert int(vsctl('get', 'Port', 'inv-p1', 'tag')) == 40
        run('systemctl', 'start', units['webd'])
        eventually(ready)
        assert get('/candidate')['intents'], 'rollback discarded user intent'
        notes.append('webd stopped and mgrd SIGKILL: durable same-boot deadline did not extend; independent watchdog restored touched fields after the real confirmation timeout')

        broken, _ = stage(port, 20)
        eventually(lambda: int(vsctl('get', 'Port', port, 'tag')) == 20)
        assert not client_connected(), 'management TLS path did not actually break'
        # Neither an HTTP handler nor browser remains alive to drive recovery.
        run('systemctl', 'stop', units['webd'])
        run('systemctl', 'kill', '--signal=SIGKILL', units['mgrd'])
        eventually(lambda: durable(broken)['state'] == 'rolled-back', timeout=45)
        assert durable(broken)['confirmation'] is None, 'unreachable apply opened confirmation'
        assert int(vsctl('get', 'Port', port, 'tag')) == 10
        run('systemctl', 'start', units['webd'])
        eventually(ready)
        eventually(client_connected)
        notes.append('kernel OVS access VLAN isolated a real namespace client; failed TCP probes withheld confirmation; mgrd restart restored VLAN and actual management TLS connectivity with webd stopped')

        revoked, _ = stage('inv-p1', 42)
        awaiting(revoked)
        session = get('/session')
        assert call('/session', 'DELETE', extra_headers={
            'Origin': f'https://127.0.0.1:{https_port}', 'X-OVS-CSRF-Token': session['csrf_token']})[0] == 204
        eventually(lambda: durable(revoked)['state'] == 'rolled-back')
        login()
        assert int(vsctl('get', 'Port', 'inv-p1', 'tag')) == 40
        notes.append('revoking the initiating session causes server-authoritative compensation without storing a bearer in the journal')

        conflict, _ = stage('inv-p1', 43)
        awaiting(conflict)
        vsctl('set', 'Port', 'inv-p1', 'tag=44', 'other_config:synthetic=preserved')
        decide(conflict, 'confirm', expected=409)
        decide(conflict, 'rollback')
        eventually(lambda: durable(conflict)['state'] == 'rollback-conflict')
        assert int(vsctl('get', 'Port', 'inv-p1', 'tag')) == 44
        db = sqlite3.connect('file:' + str(manager_db) + '?mode=ro', uri=True)
        try:
            assert db.execute('SELECT count(*) FROM operation_protections WHERE transaction_id=?', (conflict,)).fetchone()[0] == 1
            assert db.execute('SELECT transaction_id FROM last_known_good').fetchall() == [(normal,)]
        finally:
            db.close()
        notes.append('external overlapping VLAN edit blocks confirmation and produces rollback conflict; protection and the single previously confirmed Last Known Good remain intact')

        # Corrupt only this disposable manager DB after clean service shutdown.
        run('systemctl', 'stop', units['mgrd'])
        manager_db.write_bytes(b'synthetic-invalid-manager-database')
        for suffix in ('-wal', '-shm'):
            Path(str(manager_db) + suffix).unlink(missing_ok=True)
        run('systemctl', 'reset-failed', units['mgrd'])
        run('systemctl', 'start', units['mgrd'])
        eventually(lambda: call('/transactions/' + conflict)[0] == 503)
        assert int(vsctl('get', 'Port', 'inv-p1', 'tag')) == 44
        notes.append('corrupt manager.db fails closed; it neither confirms nor invents an unjournalled rollback')
        return {'checks': notes, 'metrics': metrics}
    finally:
        run('systemctl', 'stop', units['mgrd'], units['webd'], check=False)
        if listener is not None:
            listener.terminate()
            listener.communicate(timeout=5)
        # These are literal names generated inside this disposable fixture.
        run('ip', 'link', 'delete', port, check=False)
        run('ip', 'netns', 'delete', namespace, check=False)
        try:
            if exercise is not None:
                vsctl('--if-exists', 'del-br', 'br-ui-parent')
                vsctl('--if-exists', 'del-br', 'br-ui-police')
                vsctl('--if-exists', 'del-br', 'br-ui-top')
                vsctl('--if-exists', 'del-br', 'br-ui-top-dst')
            vsctl('--if-exists', 'del-br', bridge)
        finally:
            (Path('/etc/systemd/system') / units['mgrd']).write_text(original_unit)
            runtime_config.write_text(original_config)
