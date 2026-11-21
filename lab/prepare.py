#!/usr/bin/env python3
"""Own Lab routes and one exact Engine run through its final settlement.

The output journals actual preparation and run ownership. Collection captures the
route receipts in an immutable TypeScript definition; execution is explicitly a
draft run, not publication. Cancellation settles that exact run before retiring
its routes.
The Engine owns every carrier mutation; this program never invokes ADB or HDC.
"""
import argparse
import base64
import hashlib
import http.client
import ipaddress
import json
import math
import os
from pathlib import Path
import signal
import socket
import ssl
import time
import urllib.error
import urllib.request
from urllib.parse import urlsplit
import uuid


# The RPC envelope can fail after dispatch, or report an existing pending intent.
# These responses do not establish that a mutation was rejected before effect.
UNKNOWN_RPC_CODES = frozenset(('MUTATION_RESULT_ENCODING_FAILED',
                               'MUTATION_RESULT_NOT_DURABLE',
                               'REQUEST_PENDING_RECONCILIATION'))


class RPCError(RuntimeError):
    def __init__(self, code, method, request_id, unknown=False):
        super().__init__(code)
        self.code, self.method, self.request_id, self.unknown = code, method, request_id, unknown


class UnixHTTPConnection(http.client.HTTPConnection):
    def __init__(self, path):
        super().__init__('localhost', timeout=120)
        self.path = path

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.path)


class Engine:
    def __init__(self, path, workspace):
        if not os.path.isabs(path) or not workspace:
            raise ValueError('explicit Engine operator socket and workspace are required')
        self.path, self.workspace = path, workspace

    def call(self, method, params, request_id=None):
        request_id = request_id or f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}'
        body = json.dumps({'method': method, 'workspaceId': self.workspace,
                           'requestId': request_id, 'params': params}).encode()
        connection = UnixHTTPConnection(self.path)
        try:
            connection.request('POST', '/rpc', body, {'Content-Type': 'application/json'})
            response = connection.getresponse()
            value = json.loads(response.read())
            if not isinstance(value, dict):
                raise ValueError('Engine response is not an object')
        except (OSError, http.client.HTTPException, ValueError) as error:
            # An interrupted create/close is queried by its original routeId.
            # No transport exception authorizes resending the mutation.
            raise RPCError('LAB_ENGINE_RPC_UNCONFIRMED', method, request_id, True) from error
        finally:
            connection.close()
        if value.get('error'):
            failure = value['error']
            if not isinstance(failure, dict) or not isinstance(failure.get('code'), str) or not failure['code']:
                raise RPCError('LAB_ENGINE_RESPONSE_INVALID', method, request_id, True)
            raise RPCError(failure['code'], method, request_id,
                           failure['code'] in UNKNOWN_RPC_CODES)
        if not 200 <= response.status < 300 or 'result' not in value:
            raise RPCError('LAB_ENGINE_RESPONSE_INVALID', method, request_id, True)
        return value['result']


def origin(value):
    if not isinstance(value, str):
        raise ValueError('origin must be a string')
    parsed = urlsplit(value)
    if (parsed.scheme not in ('http', 'https') or not parsed.hostname or parsed.username is not None
            or parsed.password is not None or parsed.path or parsed.query or parsed.fragment
            or value.endswith(('?', '#'))):
        raise ValueError('expected an explicit HTTP(S) origin without credentials or path')
    try:
        ipaddress.ip_address(parsed.hostname)
        port = parsed.port
    except ValueError as error:
        raise ValueError('route origin requires an explicit IP and valid port') from error
    if port is not None and not 1 <= port <= 65535:
        raise ValueError('route origin port is invalid')
    return value


def lan_origin(value):
    return value if value == 'auto' else origin(value)


def fixture_network(preparation):
    network = preparation.get('network')
    if not isinstance(network, dict) or network.get('state') not in ('ready', 'changed', 'unavailable'):
        raise ValueError('LAB_FIXTURE_NETWORK_INVALID: server did not declare its current network state')
    if isinstance(preparation.get('tlsFixture'), dict) and network['state'] != 'ready':
        raise ValueError('LAB_FIXTURE_NETWORK_' + network['state'].upper() +
                         ': the backend LAN binding is no longer current; its owner must restart the fixture before preparing devices')
    for name in ('lanOrigins', 'unavailableOrigins'):
        entries = network.get(name)
        if (not isinstance(entries, list) or any(not isinstance(entry, str) for entry in entries)
                or len(set(entries)) != len(entries)):
            raise ValueError('LAB_FIXTURE_NETWORK_INVALID: invalid ' + name)
        for entry in entries:
            parsed = urlsplit(origin(entry))
            if ipaddress.ip_address(parsed.hostname).is_loopback:
                raise ValueError('LAB_FIXTURE_NETWORK_INVALID: LAN origins cannot be loopback')
    if network['state'] == 'ready' and network['unavailableOrigins']:
        raise ValueError('LAB_FIXTURE_NETWORK_INVALID: ready server advertises unavailable origins')
    return network


def selected_lan_origin(value, host_origin, declaration, network):
    if value == 'auto':
        if not isinstance(declaration.get('tlsFixture'), dict):
            raise ValueError('LAB_FIXTURE_AUTO_REQUIRES_TLS: start the backend with automatic fixture TLS or select an explicit LAN origin')
        candidates = [entry for entry in network['lanOrigins']
                      if urlsplit(entry).scheme == urlsplit(host_origin).scheme]
        if len(candidates) != 1:
            raise ValueError('LAB_FIXTURE_LAN_UNAVAILABLE_OR_AMBIGUOUS: the fixture must advertise one current LAN origin for this protocol')
        value = candidates[0]
    selected = origin(value)
    if ipaddress.ip_address(urlsplit(selected).hostname).is_loopback:
        raise ValueError('direct LAN origin cannot be loopback')
    return selected


def server_preparation(address):
    # Preserve normal system TLS verification and do not inherit a proxy route.
    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, request, fp, code, message, headers, new_url):
            return None
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
    try:
        response = client.open(address + '/qa/preparation', timeout=10)
    except urllib.error.HTTPError as error:
        error.close()
        raise
    with response:
        value = json.load(response)
    instance = value.get('instance') if isinstance(value, dict) else None
    if not isinstance(instance, str) or not instance:
        raise ValueError('Lab server did not return a process instance')
    return value


def server_instance(address):
    return server_preparation(address)['instance']


def read_tls_fixture(path, host_origin, instance):
    raw = path.read_bytes()
    value = json.loads(raw)
    if (not isinstance(value, dict) or value.get('version') != 'vilox-lab-fixture-tls-2'
            or value.get('instance') != instance):
        raise ValueError('TLS fixture receipt/control server identity mismatch')
    for name in ('httpOrigins', 'tlsOrigins'):
        entries = value.get(name)
        if (not isinstance(entries, list) or not entries or any(not isinstance(entry, str) for entry in entries)
                or len(set(entries)) != len(entries)):
            raise ValueError('TLS fixture origins missing/duplicated')
        for entry in entries:
            origin(entry)
            if urlsplit(entry).scheme != ('https' if name == 'tlsOrigins' else 'http'):
                raise ValueError('TLS fixture origin scheme mismatch')
    if host_origin not in value['httpOrigins'] or server_preparation(host_origin).get('tlsFixture') != value:
        raise ValueError('TLS fixture receipt/control server identity mismatch')
    if not isinstance(value.get('caDerBase64'), str):
        raise ValueError('TLS fixture CA unavailable')
    certificate = base64.b64decode(value['caDerBase64'], validate=True)
    if not certificate or hashlib.sha256(certificate).hexdigest() != value.get('caSha256'):
        raise ValueError('TLS fixture CA hash mismatch')
    if (not isinstance(value.get('caSha256'), str) or len(value['caSha256']) != 64
            or any(character not in '0123456789abcdef' for character in value['caSha256'])
            or not isinstance(value.get('leafSha256'), str) or len(value['leafSha256']) != 64
            or any(character not in '0123456789abcdef' for character in value['leafSha256'])):
        raise ValueError('TLS fixture leaf hash unavailable')
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    context.check_hostname = True
    context.verify_mode = ssl.CERT_REQUIRED
    context.load_verify_locations(cadata=ssl.DER_cert_to_PEM_cert(certificate))
    if context.get_ca_certs(binary_form=True) != [certificate]:
        raise ValueError('TLS fixture anchor must be one complete CA certificate')
    return value, context, hashlib.sha256(raw).hexdigest()


def engine_fixture_ca(engine, fixture):
    value = engine.call('network.ca', {})
    if not isinstance(value, dict) or not isinstance(value.get('pem'), str):
        raise ValueError('Engine capture CA is unavailable')
    pem = value['pem'].strip()
    if (pem.count('-----BEGIN CERTIFICATE-----') != 1
            or pem.count('-----END CERTIFICATE-----') != 1):
        raise ValueError('Engine capture CA must contain one certificate')
    try:
        ca_der = ssl.PEM_cert_to_DER_cert(pem)
    except ValueError as error:
        raise ValueError('Engine capture CA PEM is invalid') from error
    ca_hash = hashlib.sha256(ca_der).hexdigest()
    fixture_der = base64.b64decode(fixture['caDerBase64'], validate=True)
    if (not ca_der or value.get('hash') != ca_hash or ca_der != fixture_der
            or ca_hash != fixture['caSha256']):
        raise ValueError('Lab fixture was not issued by the selected Engine CA')
    return ca_der


def probe_tls_fixture(fixture, context, control_origin):
    if control_origin not in fixture['httpOrigins']:
        raise ValueError('TLS fixture control origin is not explicit in the receipt')
    matching = [entry for entry in fixture['tlsOrigins'] if urlsplit(entry).hostname == urlsplit(control_origin).hostname]
    if len(matching) != 1:
        raise ValueError('TLS fixture requires one explicit endpoint for this control host')
    endpoint = matching[0]
    parsed = urlsplit(endpoint)
    connection = http.client.HTTPSConnection(parsed.hostname, parsed.port or 443, context=context, timeout=10)
    try:
        connection.request('GET', '/qa/preparation')
        peer = connection.sock.getpeercert(binary_form=True)
        response = connection.getresponse()
        value = json.loads(response.read())
        if (response.status != 200 or hashlib.sha256(peer).hexdigest() != fixture['leafSha256']
                or value.get('instance') != fixture['instance'] or value.get('tlsFixture') != fixture):
            raise ValueError('TLS fixture live certificate/server identity mismatch')
    finally:
        connection.close()
    return endpoint


def write_receipt(path, receipt):
    temporary = path.with_name(path.name + '.next')
    with temporary.open('w', encoding='utf-8') as output:
        json.dump(receipt, output, indent=2)
        output.write('\n')
        output.flush()
        os.fsync(output.fileno())
    os.replace(temporary, path)


def create_route(engine, output, receipt, request):
    intent = {'routeId': request['routeId'], 'deviceId': request['deviceId'],
              'createRequestId': f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}', 'create': 'pending'}
    receipt['lifecycle']['routes'].append(intent)
    write_receipt(output, receipt)
    try:
        route = engine.call('device.route.create', request, intent['createRequestId'])
        intent['create'] = 'response_received'
    except RPCError as error:
        intent['create'] = 'unknown' if error.unknown else 'failed'
        intent['createError'] = error.code
        write_receipt(output, receipt)
        raise
    if (not isinstance(route, dict) or route.get('routeId') != request['routeId']
            or route.get('workspaceId') != engine.workspace or route.get('deviceId') != request['deviceId']
            or route.get('hostOrigin') != request['hostOrigin'] or route.get('kind') != request['kind']
            or route.get('state') != 'ready' or not route.get('proofRef')):
        raise ValueError('Engine did not return the exact ready route owner')
    if urlsplit(origin(route['deviceOrigin'])).scheme != urlsplit(request['hostOrigin']).scheme:
        raise ValueError('Engine route changed the service TLS scheme')
    intent['route'] = route
    return route


def prepared(engine, host_origin, devices, lan_origins, device_ports, output, consumer,
             read_instance=server_instance, settle_timeout=30, tls_fixture_receipt=None):
    host_origin = origin(host_origin)
    if not devices or len(set(devices)) != len(devices):
        raise ValueError('each selected device must occur exactly once')
    if set(lan_origins) - set(devices) or set(device_ports) - set(devices):
        raise ValueError('per-device route settings must name selected devices')
    declaration = server_preparation(host_origin)
    network = fixture_network(declaration)
    instance = declaration['instance']
    fixture = tls_context = fixture_ca = None
    if tls_fixture_receipt is not None:
        fixture, tls_context, fixture_hash = read_tls_fixture(tls_fixture_receipt, host_origin, instance)
        fixture_ca = engine_fixture_ca(engine, fixture)
        workspace = next((item for item in engine.call('workspace.list', {}) if item.get('workspaceId') == engine.workspace), None)
        if not workspace:
            raise ValueError('TLS fixture workspace is unavailable')
    receipt = {'collectionConfig': {'labPreparation': {'hostOrigin': host_origin,
               'serverInstance': instance, 'devices': {}}}, 'lifecycle': {'workspaceId': engine.workspace,
               'state': 'preparing', 'routes': []}}
    if fixture is not None:
        receipt['collectionConfig']['tlsFixture'] = {name: fixture[name] for name in
            ('version', 'instance', 'caDerBase64', 'caSha256', 'leafSha256', 'notAfter')}
        receipt['collectionConfig']['tlsFixture'].update({'receiptSha256': fixture_hash, 'devices': {}})
    if output.exists():
        raise ValueError('preparation output already exists; retain the previous ownership receipt')
    # Plan every selected device before creating any route. A stale fixture
    # declaration or invalid later device must not dispatch earlier carriers.
    plans = []
    for device_id in devices:
        device = engine.call('device.readiness', {'deviceId': device_id})
        if not isinstance(device, dict) or device.get('deviceId') != device_id:
            raise ValueError('Engine did not return the selected device identity')
        platform, kind = device.get('platform'), device.get('kind')
        selected_origin = host_origin
        request = {'routeId': 'lab-route-' + uuid.uuid4().hex, 'deviceId': device_id}
        if platform in ('android', 'harmony'):
            auto_lan = (platform == 'harmony' and kind == 'physical' and device_id not in device_ports
                        and isinstance(declaration.get('tlsFixture'), dict))
            if device_id in lan_origins or auto_lan:
                if device_id in device_ports:
                    raise ValueError('direct LAN routes do not take a reverse port')
                request['kind'] = 'direct'
                selected_origin = selected_lan_origin(lan_origins.get(device_id, 'auto'), host_origin, declaration, network)
                if read_instance(selected_origin) != instance:
                    raise ValueError('the selected LAN origin is a different Lab server process')
            else:
                request['kind'] = 'reverse'
                if device_id in device_ports:
                    port = device_ports[device_id]
                    if not isinstance(port, int) or isinstance(port, bool) or not 1025 <= port <= 65535:
                        raise ValueError('explicit reverse device port must be in 1025..65535')
                    request['devicePort'] = port
        elif platform == 'ios' and kind in ('simulator', 'physical'):
            if device_id in device_ports:
                raise ValueError('iOS direct routes do not take a reverse port')
            request['kind'] = 'direct'
            if kind == 'physical':
                selected_origin = selected_lan_origin(lan_origins.get(device_id, 'auto'), host_origin,
                                                      declaration, network)
                if read_instance(selected_origin) != instance:
                    raise ValueError('the selected LAN origin is a different Lab server process')
            elif device_id in lan_origins:
                raise ValueError('iOS simulator uses the explicit host origin, not a per-device LAN override')
        else:
            raise ValueError('selected device platform/runtime cannot express the route')
        request['hostOrigin'] = selected_origin
        tls_endpoint = None
        if fixture is not None and platform == 'ios':
            tls_endpoint = probe_tls_fixture(fixture, tls_context, selected_origin)
            if not all(value in workspace.get('backendOrigins', []) for value in (selected_origin, tls_endpoint)):
                raise ValueError('TLS fixture origins are not authorized by the workspace')
        plans.append((device_id, selected_origin, request, tls_endpoint))
    # Recheck the declaration after LAN/TLS probes, before the first device effect.
    current = server_preparation(host_origin)
    fixture_network(current)
    if current['instance'] != instance or current.get('network') != network:
        raise ValueError('Lab server process/network changed during route preflight')
    write_receipt(output, receipt)
    cleanup_errors = []
    try:
        for device_id, selected_origin, request, tls_endpoint in plans:
            route = create_route(engine, output, receipt, request)
            endpoint = origin(route['deviceOrigin'])
            receipt['collectionConfig']['labPreparation']['devices'][device_id] = {
                'routeId': route['routeId'], 'deviceOrigin': endpoint, 'hostOrigin': selected_origin,
                'transport': 'tls' if endpoint.startswith('https:') else 'h2c',
                'kind': route['kind'], 'proofRef': route['proofRef']}
            if tls_endpoint is not None:
                # Scoped capture re-originates TLS from the Mac. This route's
                # device address is the app's original destination and carries
                # the fixture CA as the Mac-side upstream trust.
                tls_route = create_route(engine, output, receipt, {
                    'routeId': 'lab-route-' + uuid.uuid4().hex, 'deviceId': device_id, 'kind': 'direct',
                    'hostOrigin': tls_endpoint,
                    'upstreamTls': {'caDer': base64.b64encode(fixture_ca).decode('ascii')}})
                if tls_route.get('deviceOrigin') != tls_endpoint:
                    raise ValueError('Engine TLS fixture route does not expose the original fixture origin')
                receipt['collectionConfig']['tlsFixture']['devices'][device_id] = {
                    'origin': tls_endpoint, 'controlOrigin': selected_origin,
                    'routeId': route['routeId'], 'routeProofRef': route['proofRef']}
            write_receipt(output, receipt)
        receipt['lifecycle']['state'] = 'ready'
        for address in {host_origin, *(device['hostOrigin'] for device in
                                      receipt['collectionConfig']['labPreparation']['devices'].values())}:
            if read_instance(address) != instance:
                raise ValueError('Lab server process changed during route preparation')
        write_receipt(output, receipt)
        return consumer(output, receipt['collectionConfig'], receipt)
    finally:
        def save_cleanup():
            try:
                write_receipt(output, receipt)
            except OSError:
                cleanup_errors.append('receipt-persistence')
        try:
            start_rejection = settle_run(engine, output, receipt, settle_timeout)
        except (RPCError, ValueError, RuntimeError, OSError) as error:
            receipt['lifecycle']['state'] = 'unresolved'
            receipt['lifecycle']['runError'] = str(error)
            save_cleanup()
            raise RuntimeError('LAB_RUN_UNSETTLED: routes retained; ' + str(error)) from error
        # Close only this invocation's immutable route IDs, including unknown
        # creates. Engine close serializes with that original create and proves
        # exact ownership/absence. A lost close is queried, never re-dispatched.
        for intent in reversed(receipt['lifecycle']['routes']):
            close_id = f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}'
            intent['closeRequestId'], intent['close'] = close_id, 'pending'
            save_cleanup()
            try:
                route = engine.call('device.route.close', {'routeId': intent['routeId']}, close_id)
                intent['route'], intent['close'] = route, 'response_received'
                if not isinstance(route, dict) or route.get('state') != 'closed' or not route.get('proofRef'):
                    cleanup_errors.append(intent['routeId'])
            except RPCError as error:
                intent['close'], intent['closeError'] = ('unknown' if error.unknown else 'failed'), error.code
                if error.code == 'NOT_FOUND':
                    intent['close'] = 'not_created'
                else:
                    try:
                        route = engine.call('device.route.get', {'routeId': intent['routeId']})
                        intent['route'] = route
                        if isinstance(route, dict) and route.get('state') == 'closed' and route.get('proofRef'):
                            intent['close'] = 'confirmed_closed_readonly'
                        else:
                            cleanup_errors.append(intent['routeId'])
                    except RPCError:
                        cleanup_errors.append(intent['routeId'])
            save_cleanup()
        receipt['lifecycle']['state'] = 'unresolved' if cleanup_errors else 'closed'
        save_cleanup()
        if cleanup_errors:
            raise RuntimeError('LAB_ROUTE_CLOSURE_UNCONFIRMED: ' + ','.join(cleanup_errors))
        if start_rejection:
            run = receipt['lifecycle']['run']
            raise RPCError(start_rejection, 'run.start', run['startRequestId'])


def read_run(value, engine, intent):
    if (not isinstance(value, dict) or not isinstance(value.get('runId'), str) or not value['runId']
            or value.get('workspaceId') != engine.workspace
            or value.get('definitionHash') != intent['definitionHash']
            or value.get('deviceIds') != intent['deviceIds']
            or value.get('kind') != intent['kind']
            or value.get('coverageTargets') != intent['coverageTargets']
            or intent.get('runId') and value['runId'] != intent['runId']):
        raise ValueError('Engine did not return the exact owned run')
    intent['runId'], intent['run'] = value['runId'], value
    intent['state'] = 'sealed' if value.get('sealedAt') else 'running'
    return value


def settle_run(engine, output, receipt, timeout):
    intent = receipt['lifecycle'].get('run')
    if not intent or intent['state'] in ('not_started', 'start_rejected', 'sealed'):
        return
    if not intent.get('runId'):
        # Read the original RPC intent; an unknown start never authorizes replay.
        status = engine.call('request.status', {'method': 'run.start', 'requestId': intent['startRequestId']})
        result = status.get('result') if isinstance(status, dict) and status.get('status') == 'complete' else None
        failure = result.get('error') if isinstance(result, dict) else None
        if (isinstance(failure, dict) and isinstance(failure.get('code'), str)
                and failure['code'] and failure['code'] not in UNKNOWN_RPC_CODES):
            intent['state'], intent['startError'] = 'start_rejected', failure['code']
            write_receipt(output, receipt)
            return failure['code']
        if not isinstance(result, dict) or 'result' not in result or result.get('error'):
            raise RuntimeError('LAB_RUN_START_UNCONFIRMED: ' + intent['startRequestId'])
        read_run(result['result'], engine, intent)
        write_receipt(output, receipt)
    if intent['state'] == 'sealed':
        return
    # One cancellation attempt. Even a lost/error response is followed only by
    # status reads; it never admits another start or cancel mutation.
    if not intent.get('cancelRequestId'):
        intent['cancelRequestId'] = f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}'
        intent['state'] = 'cancel_pending'
        write_receipt(output, receipt)
        try:
            engine.call('run.cancel', {'runId': intent['runId']}, intent['cancelRequestId'])
        except RPCError as error:
            intent['cancelError'] = error.code
    deadline = time.monotonic() + timeout
    while True:
        value = read_run(engine.call('run.status', {'runId': intent['runId']}), engine, intent)
        write_receipt(output, receipt)
        if value.get('sealedAt'):
            return
        intent['state'] = 'cancel_pending'
        if time.monotonic() >= deadline:
            raise RuntimeError('LAB_RUN_CANCEL_UNCONFIRMED: ' + intent['runId'])
        time.sleep(min(0.2, max(0, deadline - time.monotonic())))


def collect_and_run(engine, entries, devices, output, config, receipt):
    coverage_targets = []
    for device_id in devices:
        selected_device = engine.call('device.readiness', {'deviceId': device_id})
        if (not isinstance(selected_device, dict) or selected_device.get('deviceId') != device_id
                or selected_device.get('platform') not in ('android', 'ios', 'harmony')
                or selected_device.get('kind') not in ('simulator', 'physical')):
            raise ValueError('selected Lab device has no exact platform/runtime coverage')
        coverage_targets.append({'platform': selected_device['platform'],
                                 'runtimeKind': selected_device['kind'],
                                 'requiredDeviceId': device_id})
    collected = engine.call('case.collect', {'entryPoints': entries, 'config': config})
    if not isinstance(collected, dict) or not isinstance(collected.get('definitionHash'), str) or not collected['definitionHash']:
        raise ValueError('Engine did not return the collected Lab definition')
    definition = collected['definitionHash']
    intent = {'definitionHash': definition, 'deviceIds': devices, 'kind': 'draft',
              'coverageTargets': coverage_targets,
              'startRequestId': f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}', 'state': 'starting'}
    receipt['lifecycle']['run'] = intent
    try:
        write_receipt(output, receipt)
    except OSError:
        intent['state'] = 'not_started'
        raise
    try:
        value = engine.call('run.start', {'definitionHash': definition, 'deviceIds': devices,
                                         'kind': 'draft', 'coverageTargets': coverage_targets}, intent['startRequestId'])
    except RPCError as error:
        intent['startError'] = error.code
        if not error.unknown:
            intent['state'] = 'start_rejected'
        write_receipt(output, receipt)
        raise
    value = read_run(value, engine, intent)
    write_receipt(output, receipt)
    while not value.get('sealedAt'):
        time.sleep(0.2)
        value = read_run(engine.call('run.status', {'runId': intent['runId']}), engine, intent)
        write_receipt(output, receipt)
    verdict = value.get('verdict')
    if not isinstance(verdict, dict) or not isinstance(verdict.get('exitCode'), int) or isinstance(verdict['exitCode'], bool):
        raise ValueError('Engine did not return the sealed run verdict')
    return 0 if verdict['exitCode'] == 0 else 1


def assignments(values, convert):
    result = {}
    for value in values:
        key, separator, data = value.partition('=')
        if not separator or not key or key in result:
            raise ValueError('each per-device setting needs one unique DEVICE_ID=VALUE')
        result[key] = convert(data)
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--engine-socket', required=True)
    parser.add_argument('--workspace', required=True)
    parser.add_argument('--host-origin', required=True)
    parser.add_argument('--device', required=True, action='append')
    parser.add_argument('--lan-origin', action='append', default=[], metavar='DEVICE_ID=ORIGIN|auto',
                        help='explicit LAN origin, or auto from the live TLS fixture; physical iOS and HarmonyOS select it by default')
    parser.add_argument('--device-port', action='append', default=[], metavar='DEVICE_ID=PORT',
                        help='pin the device port for a reverse route; otherwise Engine selects an available port')
    parser.add_argument('--output', required=True, type=Path)
    parser.add_argument('--entry-point', required=True, action='append',
                        help='TypeScript entry to collect and execute as a draft; does not publish a case version')
    parser.add_argument('--tls-fixture-receipt', type=Path,
                        help='explicit Lab fixture TLS receipt; scopes iOS App trust without modifying system trust')
    parser.add_argument('--settle-timeout', type=float, default=30, help='seconds to observe cancellation settlement before retaining routes')
    args = parser.parse_args()
    if not math.isfinite(args.settle_timeout) or args.settle_timeout <= 0:
        parser.error('--settle-timeout must be positive')
    def interrupted(_signum, _frame):
        raise InterruptedError('LAB_PREPARATION_CANCELLED')
    previous_signal = signal.signal(signal.SIGTERM, interrupted)
    try:
        output = args.output.resolve()
        engine = Engine(args.engine_socket, args.workspace)
        return prepared(engine, args.host_origin, args.device,
                        assignments(args.lan_origin, lan_origin), assignments(args.device_port, int), output,
                        lambda path, config, receipt: collect_and_run(engine, args.entry_point, args.device, path, config, receipt),
                        settle_timeout=args.settle_timeout, tls_fixture_receipt=args.tls_fixture_receipt)
    except (ValueError, RPCError, RuntimeError, OSError) as error:
        parser.exit(1, str(error) + '\n')
    finally:
        signal.signal(signal.SIGTERM, previous_signal)


if __name__ == '__main__':
    raise SystemExit(main())
