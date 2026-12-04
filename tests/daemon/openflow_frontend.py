"""Exercise an authenticated snapshot on the explicitly isolated OVS witness."""

from contextlib import ExitStack
import hashlib
import json
import os
from pathlib import Path
import socket
import struct
import subprocess
import tempfile
import uuid

from authentication import run
from spanning_tree_prepare import reconfigure_draft_fixture, set_unit_option


def verify_management_network_observation(call, vsctl, eventually, unit_path, unit, bridge, browser):
    route = '/management-network'
    code, initial, _ = call(route)
    assert code == 200 and initial['state'] == 'unconfigured' and 'interface_ref' not in initial
    native = vsctl('get', 'Interface', bridge, '_uuid').strip()

    def interface_binding():
        code, page, _ = call('/interfaces?filter=' + bridge)
        if code == 503:
            return None
        assert code == 200
        return next((row for row in page['items'] if row['name'] == bridge and row['ovs_uuid'] == native), None)

    binding = eventually(interface_binding)
    interface, generation = binding['management_id'], binding['instance_generation']
    assert all(str(uuid.UUID(value)) == value for value in (interface, native, generation))
    original = unit_path.read_text()

    def configure(native_id):
        scope = ','.join((interface, native_id, generation))
        updated = set_unit_option(original, 'observe-management-network-interface',
                                  'MANAGEMENT_NETWORK_OBSERVE_INTERFACE', scope)
        reconfigure_draft_fixture(unit_path, unit, updated)

    configure(native)
    try:
        def observed():
            # Verify the same inventory binding while the native sampler refreshes.
            code, link, _ = call('/interfaces/' + interface)
            if code == 503:
                return None
            assert code == 200 and link['ovs_uuid'] == native and link['instance_generation'] == generation
            status, report, _ = call(route)
            if status == 503:
                return None
            assert status == 200
            return report if report['linux_association'] == 'observed' else None

        report = eventually(observed)
        assert report['interface_ref'] == {'kind': 'interface', 'id': interface}
        assert report['instance_generation'] == generation and report['state'] == 'unbound'
        assert report['reason'] == 'MANAGEMENT_NETWORK_LINK_INCARNATION_UNPROVEN'
        assert report['allowed_actions'] == [] and report['source']['freshness'] == 'fresh'
        assert report['source']['observed_at'] and report['linux_observed_at']
        assert type(report['valid_for_ms']) is int and 0 < report['valid_for_ms'] <= 6000
        assert not {'ifindex', 'addresses', 'routes', 'gateway', 'native_uuid'} & report.keys()
        assert call(route + '?interface=' + interface)[0] in (400, 422)
        reports = {'matched': browser('matched', interface, generation)}

        unrelated = str(uuid.uuid4())
        assert unrelated != native
        configure(unrelated)

        def withheld():
            code, payload, _ = call(route)
            if code != 200 or payload.get('reason') != 'MANAGEMENT_NETWORK_INTERFACE_UNPROVEN':
                return None
            return payload

        refused = eventually(withheld)
        assert refused['state'] == 'unbound' and refused['allowed_actions'] == []
        assert refused['instance_generation'] is None and refused['linux_observed_at'] is None
        assert 'interface_ref' not in refused
        reports['mismatched'] = browser('mismatched', interface, generation)
    finally:
        reconfigure_draft_fixture(unit_path, unit, original)
    return {'configured_interface_verified': True, 'linux_association': 'observed',
            'management_path': 'unbound', 'active_probe': False, 'browser_reports': reports}


def verify_management_network_browser(repo, fixture, node, origin, accounts, phase, interface, generation):
    with tempfile.TemporaryDirectory(prefix='management-network-ui-', dir=fixture) as private:
        metadata = Path(private) / 'fixture.json'
        metadata.write_text(json.dumps({'origin': origin, 'username': 'browser-fdb-observer',
                                        'password': accounts['browser-fdb-observer'],
                                        'interface': interface, 'generation': generation, 'phase': phase}))
        metadata.chmod(0o600)
        result = subprocess.run([node, str(repo / 'node_modules/@playwright/test/cli.js'), 'test',
                                 '--config', str(repo / 'tests/frontend/management-network.playwright.config.ts')],
                                cwd=repo, env=dict(os.environ, OVS_MANAGEMENT_NETWORK_FIXTURE=str(metadata),
                                                   OVS_MANAGEMENT_NETWORK_PHASE=phase), timeout=100)
        assert result.returncode == 0, 'native management network browser acceptance failed'
    return 'test-results/ovs-witness/management-network-' + phase + '.xml'


def verify_controller_observation(call, vsctl, eventually, ovs, bridge, bridge_id, generation):
    route = '/openflow/controllers'
    bridge_ref = {'kind': 'bridge', 'id': bridge_id}

    def observed_connection(state, role, endpoint_state, target=None):
        def read():
            code, page, _ = call(route + '?limit=25')
            if code == 503:
                return None
            assert code == 200, 'controller observation read failed'
            assert page['instance_generation'] == generation
            return next((item for item in page['items'] if item['bridge_refs'] == [bridge_ref]
                         and item['connection_state'] == state and item['reported_role'] == role
                         and item['endpoint_state'] == endpoint_state and item.get('controller_target') == target), None)
        return eventually(read)

    # The endpoint listens only on loopback in the disposable OVS test
    # environment. A standard OpenFlow hello lets OVS publish its initial role.
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
        listener.bind(('127.0.0.1', 0))
        listener.listen(1)
        listener.settimeout(8)
        target = 'tcp:127.0.0.1:' + str(listener.getsockname()[1])
        vsctl('set-controller', bridge, target)
        try:
            connection, peer = listener.accept()
            with connection:
                assert peer[0] == '127.0.0.1'
                connection.settimeout(5)
                connection.sendall(struct.pack('!BBHI', 4, 0, 8, 1))
                active = observed_connection('connected', 'equal', 'reported', target)
                code, detail, _ = call(route + '/' + active['id'])
                assert code == 200 and detail['id'] == active['id']
                assert detail['controller_target'] == target and detail['bridge_refs'] == [bridge_ref]
                assert detail['ownership'] == active['ownership'] == 'unknown'
                assert detail['runtime_association'] == active['runtime_association'] == 'endpoint-unverified'
                assert detail['allowed_actions'] == active['allowed_actions'] == []
        finally:
            vsctl('del-controller', bridge)

    capture_route = f'/openflow/bridges/{bridge_id}/snapshots?table=7'

    def snapshot():
        code, response, _ = call(capture_route)
        if code in (409, 503):
            return None
        assert code == 200
        retained = response['snapshot']
        assert retained['instance_generation'] == generation and retained['bridge_id'] == bridge_id
        assert response['evidence']['ownership'] == 'unknown'
        return retained['id']

    original = eventually(snapshot)
    retained_route = '/openflow/snapshots/' + original

    def check_retained(status, reason=None):
        for options in ('?offset=0', '?export=true'):
            code, response, _ = call(retained_route + options)
            assert code == status, (status, code, response.get('code'))
            if reason:
                assert response['code'] == reason and 'evidence' not in response
            else:
                assert response['snapshot']['id'] == original

    check_retained(200)
    local = ovs / (bridge + '.controller-state.mgmt')
    vsctl('set-controller', bridge, 'punix:' + str(local))
    try:
        eventually(local.is_socket)
        passive = observed_connection('unknown', 'unknown', 'withheld')
        assert passive['ownership'] == 'unknown' and passive['allowed_actions'] == []
        assert passive['runtime_association'] == 'endpoint-unverified'
        assert passive['id'] != active['id'] and 'controller_target' not in passive
        check_retained(409, 'OPENFLOW_SCOPE_CHANGED')
    finally:
        vsctl('del-controller', bridge)
    replacement = eventually(snapshot)
    assert replacement != original
    check_retained(409, 'OPENFLOW_SCOPE_CHANGED')
    return {'active_reported_role': 'equal', 'passive_connection': 'unknown',
            'flow_ownership': 'unknown', 'same_instance_generation': True,
            'retained_paging_and_export_fenced_through_controller_change': True}


def verify_openflow_frontend(repo, fixture, node, origin, accounts, call, vsctl, units, ovs, eventually):
    assert node and Path(node).is_file()
    bridge = 'br-oflow-ui'
    cookie = '0xf123456789abcdef'
    with ExitStack() as cleanup:
        vsctl('add-br', bridge, '--', 'set', 'Bridge', bridge, 'datapath_type=system',
              'protocols=OpenFlow13', 'other_config:datapath-id=0277685511223355')
        cleanup.callback(vsctl, '--no-wait', '--if-exists', 'del-br', bridge)
        bridge_uuid = vsctl('get', 'Bridge', bridge, '_uuid').strip()

        def inventory_binding():
            status, payload, _ = call('/bridges?filter=' + bridge)
            if status == 503:
                return None
            assert status == 200, f'qualified Bridge inventory returned HTTP {status}'
            return next((row for row in payload['items']
                         if row['name'] == bridge and row['ovs_uuid'] == bridge_uuid), None)

        binding = eventually(inventory_binding)
        bridge_id = binding['management_id']
        endpoint = f'/openflow/bridges/{bridge_id}/snapshots?table=7'
        code, problem, _ = call(endpoint)
        assert code == 503 and problem['code'] == 'OPENFLOW_SOURCE_UNAVAILABLE'
        local = ovs / (bridge + '.mgmt')
        eventually(local.is_socket)
        ofctl = str(ovs / 'bin/ovs-ofctl')
        run(ofctl, '-O', 'OpenFlow13', 'add-flow', 'unix:' + str(local),
            f'table=7,priority=405,cookie={cookie},actions=drop')
        run(ofctl, '-O', 'OpenFlow13', 'add-flow', 'unix:' + str(local),
            f'table=8,priority=406,cookie={cookie},actions=drop')
        run(ofctl, '-O', 'OpenFlow13', 'add-group', 'unix:' + str(local),
            'group_id=17,type=all,bucket=output:LOCAL')

        control = ovs / 'switch.ctl'
        executable = ovs / 'bin/ovs-vswitchd'
        # This disposable executable and its exact profile were independently
        # checked by the witness matrix before invoking inventory.py.
        manifest = ovs / 'witness-build.json'
        assert manifest.is_file() and executable.is_file() and control.is_socket()
        unit_path = Path('/etc/systemd/system') / units['mgrd']
        original = unit_path.read_text()
        caps = 'CapabilityBoundingSet=CAP_CHOWN CAP_NET_RAW\n'
        assert units['mgrd'].startswith('ovs-mgrd-inventory-') and caps in original
        cleanup.callback(reconfigure_draft_fixture, unit_path, units['mgrd'], original)
        updated = original.replace(caps, 'CapabilityBoundingSet=CAP_CHOWN CAP_NET_RAW CAP_SYS_PTRACE\n')
        options = (
            ('openflow-observe-sockets', 'OPENFLOW_OBSERVE_SOCKETS', f'{bridge_id}={local}'),
            ('openflow-witness-socket', 'OPENFLOW_WITNESS_SOCKET', str(control)),
            ('openflow-witness-executable', 'OPENFLOW_WITNESS_EXECUTABLE', str(executable)),
            ('openflow-witness-manifest', 'OPENFLOW_WITNESS_MANIFEST', str(manifest)),
            ('openflow-witness-manifest-sha256', 'OPENFLOW_WITNESS_MANIFEST_SHA256',
             hashlib.sha256(manifest.read_bytes()).hexdigest()),
        )
        for argument, variable, value in options:
            updated = set_unit_option(updated, argument, variable, value)
        reconfigure_draft_fixture(unit_path, units['mgrd'], updated)

        # Inventory status can be 200 while the native monitor or the
        # reviewed OpenFlow source is still starting.
        selected = f'{endpoint}&row_limit=5&cookie={int(cookie, 16)}&groups_meters=true'

        def scoped_source_ready():
            status, payload, _ = call(selected)
            if status == 503 or (status == 409 and isinstance(payload, dict) and
                                 payload.get('code') == 'OPENFLOW_SCOPE_CHANGED'):
                return False
            assert status == 200, f'qualified OpenFlow readiness returned HTTP {status}'
            evidence = payload.get('evidence', {})
            return (payload.get('snapshot', {}).get('bridge_id') == bridge_id and
                    evidence.get('source') == 'openflow-1.3-unix' and
                    any(row.get('table') == 7 and row.get('priority') == 405 and row.get('cookie') == cookie
                        for row in (evidence.get('rows') or [])) and
                    any(row.get('group_id') == 17 for row in (evidence.get('group_rows') or [])))

        eventually(scoped_source_ready)

        metadata = fixture / 'openflow-browser-private.json'
        cleanup.callback(metadata.unlink, missing_ok=True)
        metadata.write_text(json.dumps({'origin': origin, 'accounts': accounts, 'bridge': bridge,
                                        'bridgeId': bridge_id, 'cookie': cookie}))
        metadata.chmod(0o600)
        result = subprocess.run([node, str(repo / 'node_modules/@playwright/test/cli.js'), 'test',
                                 '--config', str(repo / 'tests/frontend/openflow.playwright.config.ts')],
                                cwd=repo, env=dict(os.environ, OVS_OPENFLOW_FRONTEND_FIXTURE=str(metadata)),
                                timeout=100)
        assert result.returncode == 0, 'qualified native OpenFlow browser acceptance failed'
        assert vsctl('get', 'Bridge', bridge, '_uuid').strip() == binding['ovs_uuid']
        controllers = verify_controller_observation(call, vsctl, eventually, ovs, bridge, bridge_id,
                                                    binding['instance_generation'])
        def management_network_browser(phase, interface, generation):
            return verify_management_network_browser(repo, fixture, node, origin, accounts, phase, interface, generation)

        management_network = verify_management_network_observation(
            call, vsctl, eventually, unit_path, units['mgrd'], bridge, management_network_browser)
        return {'verified': True, 'backend': 'qualified local OpenFlow 1.3 / HTTPS / Unix IPC',
                'report': 'test-results/ovs-witness/openflow.xml',
                'default_source_disabled': True, 'credentials_persisted_in_artifacts': False,
                'controller_observation': controllers, 'management_network_observation': management_network}
