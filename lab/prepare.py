#!/usr/bin/env python3
"""Own Lab routes and one exact Engine run through its final settlement.

The output journals actual preparation and run ownership. Collection captures the
route receipts in an immutable TypeScript definition; execution is explicitly a
draft run, not publication. An explicit interruption cancels and settles that
exact run before retiring its routes. Losing the observation RPC retains the
Engine-owned run and its resources, with the original run ID in the receipt.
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
import sys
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
    def __init__(self, code, method, request_id, unknown=False, data=None):
        detail = code if data is None else code + ' ' + json.dumps(data)[:2000]
        super().__init__(detail)
        self.code, self.method, self.request_id, self.unknown = code, method, request_id, unknown
        self.data = data


class RunObservationError(RuntimeError):
    def __init__(self, run_id, last_observed, cause):
        super().__init__(f'LAB_RUN_OBSERVATION_LOST: {run_id}: '
                         f'{getattr(cause, "code", str(cause))}')
        self.run_id = run_id
        self.last_observed = last_observed
        self.cause = cause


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
                           failure['code'] in UNKNOWN_RPC_CODES, failure.get('data'))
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
    if isinstance(declaration.get('tlsFixture'), dict) and network['state'] != 'ready':
        raise ValueError('LAB_FIXTURE_NETWORK_' + network['state'].upper() +
                         ': refresh the fixture LAN binding before preparing devices that use it')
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
        primary_tls = fixture is not None and platform in ('android', 'harmony')
        if platform in ('android', 'harmony'):
            auto_lan = (device_id not in device_ports and
                        ((primary_tls and platform == 'android') or
                         (platform == 'harmony' and kind == 'physical' and
                          isinstance(declaration.get('tlsFixture'), dict))))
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
        if fixture is not None and (platform == 'ios' or primary_tls):
            tls_endpoint = probe_tls_fixture(fixture, tls_context, selected_origin)
            if not all(value in workspace.get('backendOrigins', []) for value in (selected_origin, tls_endpoint)):
                raise ValueError('TLS fixture origins are not authorized by the workspace')
        if primary_tls:
            request['hostOrigin'] = tls_endpoint
        qualification_tls = None
        if fixture is not None and platform == 'harmony' and kind == 'simulator' and not any(plan[5] for plan in plans):
            lan_http = selected_lan_origin('auto', host_origin, declaration, network)
            if read_instance(lan_http) != instance:
                raise ValueError('the selected LAN origin is a different Lab server process')
            qualification_tls = probe_tls_fixture(fixture, tls_context, lan_http)
            if qualification_tls not in workspace.get('backendOrigins', []):
                raise ValueError('TLS fixture origins are not authorized by the workspace')
        plans.append((device_id, selected_origin, request, tls_endpoint, primary_tls, qualification_tls))
    # Recheck the process before any effects. Only preparations that use a
    # LAN endpoint depend on the fixture's LAN declaration.
    current = server_preparation(host_origin)
    current_network = fixture_network(current)
    uses_lan = any(not ipaddress.ip_address(urlsplit(plan[1]).hostname).is_loopback or plan[5] is not None for plan in plans)
    if current['instance'] != instance or uses_lan and current_network != network:
        raise ValueError('Lab server process/network changed during route preflight')
    write_receipt(output, receipt)
    cleanup_errors = []
    try:
        for device_id, selected_origin, request, tls_endpoint, primary_tls, qualification_tls in plans:
            route = create_route(engine, output, receipt, request)
            endpoint = origin(route['deviceOrigin'])
            receipt['collectionConfig']['labPreparation']['devices'][device_id] = {
                'routeId': route['routeId'], 'deviceOrigin': endpoint, 'hostOrigin': request['hostOrigin'],
                'transport': 'tls' if endpoint.startswith('https:') else 'h2c',
                'kind': route['kind'], 'proofRef': route['proofRef']}
            if primary_tls:
                if not endpoint.startswith('https://'):
                    raise ValueError('Engine route changed the TLS fixture transport')
                receipt['collectionConfig']['tlsFixture']['devices'][device_id] = {
                    'origin': endpoint, 'controlOrigin': tls_endpoint,
                    'routeId': route['routeId'], 'routeProofRef': route['proofRef']}
            elif tls_endpoint is not None:
                # Scoped capture re-originates TLS from the Mac. This route's
                # device address is the app's original destination. The Engine
                # decides upstream trust itself (system roots plus the single
                # Vilox CA that issued the fixture); callers never choose it.
                tls_route = create_route(engine, output, receipt, {
                    'routeId': 'lab-route-' + uuid.uuid4().hex, 'deviceId': device_id, 'kind': 'direct',
                    'hostOrigin': tls_endpoint})
                if tls_route.get('deviceOrigin') != tls_endpoint:
                    raise ValueError('Engine TLS fixture route does not expose the original fixture origin')
                receipt['collectionConfig']['tlsFixture']['devices'][device_id] = {
                    'origin': tls_endpoint, 'controlOrigin': selected_origin,
                    'routeId': tls_route['routeId'], 'routeProofRef': tls_route['proofRef']}
            if qualification_tls is not None:
                # tls-preapplication needs one direct HTTPS route to the fixture's
                # LAN endpoint, alongside the device's ordinary primary route.
                qualification = create_route(engine, output, receipt, {
                    'routeId': 'lab-route-' + uuid.uuid4().hex, 'deviceId': device_id, 'kind': 'direct',
                    'hostOrigin': qualification_tls})
                if qualification.get('deviceOrigin') != qualification_tls or qualification.get('state') != 'ready':
                    raise ValueError('Engine qualification route does not expose the fixture TLS origin')
                receipt['collectionConfig']['tlsPreapplicationQualification'] = {
                    'serverInstance': instance, 'deviceId': device_id, 'httpOrigin': endpoint,
                    'tlsRoute': {name: qualification[name] for name in
                                 ('routeId', 'deviceOrigin', 'hostOrigin', 'state', 'proofRef')}}
            write_receipt(output, receipt)
        receipt['lifecycle']['state'] = 'ready'
        for address in {plan[1] for plan in plans} | {host_origin}:
            if read_instance(address) != instance:
                raise ValueError('Lab server process changed during route preparation')
        write_receipt(output, receipt)
        return consumer(output, receipt['collectionConfig'], receipt)
    finally:
        # A status-read failure loses only this observer. The Engine still owns
        # the Run and every route/session selected by it; cancelling here would
        # turn a client disconnect into a business cancellation.
        observation_lost = sys.exc_info()[0] is RunObservationError
        def save_cleanup():
            try:
                write_receipt(output, receipt)
            except OSError:
                cleanup_errors.append('receipt-persistence')
        run_error = start_rejection = None
        if not observation_lost:
            try:
                start_rejection = settle_run(engine, output, receipt, settle_timeout)
            except (RPCError, ValueError, RuntimeError, OSError) as error:
                run_error = error
        network_cleanup_errors = [] if observation_lost else stop_network_sessions(engine, output, receipt)
        if run_error is not None:
            receipt['lifecycle']['state'] = 'unresolved'
            receipt['lifecycle']['runError'] = str(run_error)
            save_cleanup()
            raise RuntimeError('LAB_RUN_UNSETTLED: routes retained; ' + str(run_error)) from run_error
        # Close only this invocation's immutable route IDs, including unknown
        # creates. Engine close serializes with that original create and proves
        # exact ownership/absence. A lost close is queried, never re-dispatched.
        for intent in ([] if observation_lost else reversed(receipt['lifecycle']['routes'])):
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
        if observation_lost:
            receipt['lifecycle']['state'] = 'observation_lost'
        else:
            receipt['lifecycle']['state'] = 'unresolved' if cleanup_errors or network_cleanup_errors else 'closed'
        save_cleanup()
        if not observation_lost:
            if cleanup_errors:
                raise RuntimeError('LAB_ROUTE_CLOSURE_UNCONFIRMED: ' + ','.join(cleanup_errors))
            if network_cleanup_errors:
                raise RuntimeError('LAB_NETWORK_SESSION_CLOSURE_UNCONFIRMED: ' +
                                   ','.join(network_cleanup_errors))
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
    revision = value.get('assignmentRevision')
    sessions = value.get('networkSessions')
    if sessions is None:
        sessions = {}
        value['networkSessions'] = sessions
    if (type(revision) is not int or revision < 0 or not isinstance(sessions, dict)
            or any(device not in intent['deviceIds'] or not isinstance(ref, str) or not ref
                   for device, ref in sessions.items())):
        raise ValueError('Engine returned an invalid run assignment')
    previous = intent.get('run')
    if previous is None:
        if revision != 0 or sessions != (intent['networkSessions'] or {}):
            raise ValueError('Engine did not return the original run assignment')
    else:
        # Only the accepted Run can publish a new binding through run.assign.
        # Keep separately owned replacement sessions out of this helper's
        # cleanup inventory while retaining its fixture until the Run seals.
        previous_revision = previous['assignmentRevision']
        if (revision < previous_revision
                or revision == previous_revision and sessions != previous['networkSessions']):
            raise ValueError('Engine returned a changed run assignment without a new revision')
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


def recover_request(engine, method, request_id):
    status = engine.call('request.status', {'method': method, 'requestId': request_id})
    if not isinstance(status, dict) or status.get('status') != 'complete':
        raise RuntimeError(f'{method.upper().replace(".", "_")}_UNCONFIRMED: {request_id}')
    result = status.get('result')
    if not isinstance(result, dict):
        raise RuntimeError(f'{method.upper().replace(".", "_")}_RESPONSE_INVALID: {request_id}')
    failure = result.get('error')
    if failure:
        if not isinstance(failure, dict) or not isinstance(failure.get('code'), str) or not failure['code']:
            raise RuntimeError(f'{method.upper().replace(".", "_")}_RESPONSE_INVALID: {request_id}')
        raise RPCError(failure['code'], method, request_id, failure['code'] in UNKNOWN_RPC_CODES)
    if 'result' not in result:
        raise RuntimeError(f'{method.upper().replace(".", "_")}_RESPONSE_INVALID: {request_id}')
    return result['result']


def mutation(engine, intent, method, params):
    request_id = intent['requestId']
    try:
        return engine.call(method, params, request_id)
    except RPCError as error:
        intent['error'] = error.code
        if not error.unknown:
            intent['state'] = 'rejected'
            raise
        intent['state'] = 'unknown'
        result = recover_request(engine, method, request_id)
        intent['state'] = 'response_recovered'
        return result


def projected_network_session(engine, device_id, definition, session_ref):
    values = engine.call('network.testSessions', {'deviceId': device_id, 'definitionHash': definition})
    if not isinstance(values, list):
        raise ValueError('Engine did not return the NetworkTestSession projection')
    matches = [value for value in values if isinstance(value, dict) and value.get('sessionRef') == session_ref]
    if len(matches) != 1 or matches[0].get('deviceId') != device_id:
        raise ValueError('Engine did not return the exact owned NetworkTestSession')
    return matches[0]


def listed_network_sessions(engine, device_id, definition):
    values = engine.call('network.testSessions', {'deviceId': device_id, 'definitionHash': definition})
    if not isinstance(values, list) or any(
            not isinstance(value, dict) or value.get('deviceId') != device_id
            or not isinstance(value.get('sessionRef'), str) or not value.get('sessionRef')
            for value in values):
        raise ValueError('Engine did not return exact NetworkTestSession projections')
    return values


def authorize_network_session(engine, output, receipt, intent):
    authorization = intent.get('authorization')
    if not isinstance(authorization, dict):
        raise ValueError('authorization_required NetworkTestSession has no exact authorization facts')
    scope_hash = authorization.get('scopeHash')
    plan_hash = authorization.get('configurationPlanHash')
    if (not isinstance(scope_hash, str) or not scope_hash
            or not isinstance(plan_hash, str) or len(plan_hash) != 64):
        raise ValueError('authorization_required NetworkTestSession has invalid authorization facts')
    authorize = {'requestId': f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}',
                 'state': 'authorizing', 'scopeHash': scope_hash, 'configurationPlanHash': plan_hash}
    intent['authorize'] = authorize
    write_receipt(output, receipt)
    result = mutation(engine, authorize, 'network.authorize', {
        'sessionId': intent['sessionRef'], 'expectedGeneration': intent['revision'],
        'scopeHash': scope_hash, 'configurationPlanHash': plan_hash})
    if not isinstance(result, dict) or result.get('sessionId') != intent['sessionRef']:
        raise ValueError('Engine did not return the exact authorized network Session')
    authorize['state'] = 'complete'
    write_receipt(output, receipt)


def await_network_session(engine, output, receipt, intent, result):
    deadline = time.monotonic() + 45
    session_ref = intent['sessionRef']
    observed_ca = False
    while True:
        revision = result.get('revision')
        if not isinstance(revision, str) or not revision:
            raise ValueError('Engine did not return the current NetworkTestSession revision')
        state = result.get('state')
        authorization = result.get('authorization')
        intent.update({'revision': revision, 'state': state, 'authorization': authorization})
        write_receipt(output, receipt)
        if state == 'authorization_required' and authorization and 'authorize' not in intent:
            authorize_network_session(engine, output, receipt, intent)
        elif time.monotonic() < deadline and (
                state == 'preparing' or state == 'ca_required' and not observed_ca):
            observed_ca = observed_ca or state == 'ca_required'
            verify = {'requestId': f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}',
                      'state': 'verifying'}
            intent['verify'] = verify
            write_receipt(output, receipt)
            current = mutation(engine, verify, 'network.verify', {'sessionId': session_ref})
            if not isinstance(current, dict) or current.get('sessionId') != session_ref:
                raise ValueError('Engine did not verify the exact NetworkTestSession')
            facts = current.get('capture', {}).get('facts', {})
            verify.update({'state': 'complete', 'code': facts.get('errorCode'),
                           'systemConsent': facts.get('systemConsent')})
            write_receipt(output, receipt)
            # iPhone authorization can complete capture preparation without
            # observing trust. Verify the exact session before treating the CA
            # as missing, and stop if the device still does not trust it.
            observed_ca = observed_ca or current['capture'].get('state') == 'ready'
            if current['capture'].get('state') == 'preparing':
                time.sleep(min(1, max(0, deadline - time.monotonic())))
        else:
            return result
        result = projected_network_session(engine, intent['deviceId'], intent['definitionHash'], session_ref)


def start_network_sessions(engine, output, receipt, devices, definition):
    intents = {}
    initial_sessions = {}
    receipt['lifecycle']['networkSessions'] = intents
    for device_id in devices:
        intent = {'deviceId': device_id, 'definitionHash': definition,
                  'requestId': f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}',
                  'state': 'starting'}
        intent['priorSessionRefs'] = sorted(
            value['sessionRef'] for value in listed_network_sessions(engine, device_id, definition))
        intents[device_id] = intent
        write_receipt(output, receipt)
        result = mutation(engine, intent, 'network.testSession.start', {
            'deviceId': device_id, 'definitionHash': definition,
            'authority': {'kind': 'definition', 'definitionHash': definition}})
        if (not isinstance(result, dict) or result.get('deviceId') != device_id
                or not isinstance(result.get('sessionRef'), str) or not result['sessionRef']
                or not isinstance(result.get('revision'), str) or not result['revision']):
            raise ValueError('Engine did not return the exact owned NetworkTestSession')
        intent['sessionRef'] = result['sessionRef']
        intent.update({'revision': result['revision'], 'state': result.get('state'),
                       'authorization': result.get('authorization')})
        initial_sessions[device_id] = result
        write_receipt(output, receipt)
    for device_id, intent in intents.items():
        result = initial_sessions[device_id]
        result = await_network_session(engine, output, receipt, intent, result)
        network, ca = result.get('network'), result.get('ca')
        device = result.get('device')
        if (result.get('state') != 'ready'
                or not isinstance(device, dict) or device.get('state') != 'ready'
                or not isinstance(network, dict) or network.get('state') != 'ready'
                or not isinstance(ca, dict) or ca.get('state') not in ('ready', 'not_required')):
            code = next((status.get('code') for status in (device, network, ca)
                         if isinstance(status, dict) and status.get('state') == 'not_ready'
                         and status.get('code')), None)
            if result.get('state') == 'preparing':
                verify = intent.get('verify', {})
                consent = verify.get('systemConsent') or {}
                code = verify.get('code') or (
                    'LAB_SYSTEM_VPN_CONSENT_PENDING' if consent.get('state') == 'pending'
                    else 'LAB_NETWORK_SESSION_PREPARATION_TIMEOUT')
            code = code or (result.get('code') if isinstance(result, dict) else None) or 'NETWORK_TEST_SESSION_NOT_READY'
            raise RuntimeError(f'{device_id}: {code}')
        intent['state'] = 'ready'
        write_receipt(output, receipt)
    return {device_id: intent['sessionRef'] for device_id, intent in intents.items()}


def stop_network_sessions(engine, output, receipt):
    failures = []
    intents = receipt['lifecycle'].get('networkSessions', {})
    if not isinstance(intents, dict):
        return failures
    for device_id, intent in intents.items():
        session_ref = intent.get('sessionRef')
        if intent.get('state') == 'stopped':
            continue
        try:
            if not isinstance(session_ref, str) or not session_ref:
                prior = intent.get('priorSessionRefs')
                if not isinstance(prior, list) or any(not isinstance(value, str) for value in prior):
                    raise ValueError('LAB_NETWORK_SESSION_START_BASELINE_INVALID')
                candidates = [value for value in listed_network_sessions(
                    engine, device_id, intent['definitionHash'])
                              if value.get('sessionRef') not in set(prior)]
                if not candidates:
                    if intent.get('state') == 'unknown':
                        raise ValueError('LAB_NETWORK_SESSION_START_UNCONFIRMED')
                    intent['state'] = 'not_created'
                    write_receipt(output, receipt)
                    continue
                if len(candidates) != 1:
                    raise ValueError('LAB_NETWORK_SESSION_START_RECOVERY_AMBIGUOUS')
                current = candidates[0]
                session_ref = current.get('sessionRef')
                if not isinstance(session_ref, str) or not session_ref:
                    raise ValueError('LAB_NETWORK_SESSION_START_RECOVERY_INVALID')
                intent.update({'sessionRef': session_ref, 'revision': current.get('revision'),
                               'state': current.get('state'), 'startRecoveredFrom': 'testSessions'})
                write_receipt(output, receipt)
            try:
                current = projected_network_session(engine, device_id, intent['definitionHash'], session_ref)
                revision = current.get('revision')
            except (RPCError, ValueError, RuntimeError):
                current = None
                revision = intent.get('revision')
            if not isinstance(revision, str) or not revision:
                failures.append(session_ref)
                continue
            stop = {'requestId': f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}',
                    'state': 'stopping'}
            intent['stop'] = stop
            write_receipt(output, receipt)
            result = mutation(engine, stop, 'network.testSession.stop', {
                'sessionRef': session_ref, 'expectedRevision': revision})
            if (not isinstance(result, dict) or result.get('sessionRef') != session_ref
                    or not result.get('closed')):
                raise ValueError('LAB_NETWORK_SESSION_STOP_UNCONFIRMED')
            stop['state'] = 'complete'
            intent['state'] = 'stopped'
            write_receipt(output, receipt)
        except (RPCError, ValueError, RuntimeError) as error:
            intent['state'] = 'cleanup_failed'
            intent['cleanupError'] = str(error)
            failures.append(session_ref)
            write_receipt(output, receipt)
    return failures


def selected_manifest(collected, test_ids):
    manifest = collected.get('manifest')
    if not isinstance(manifest, list) or any(
            not isinstance(test, dict) or not isinstance(test.get('testId'), str)
            or not test['testId'] for test in manifest):
        raise ValueError('Engine did not return the collected Lab manifest')
    if test_ids is None:
        return manifest
    wanted = set(test_ids)
    selected = [test for test in manifest if test['testId'] in wanted]
    if {test['testId'] for test in selected} != wanted:
        missing = sorted(wanted - {test['testId'] for test in manifest})
        raise ValueError(f'The selected Lab test IDs are not in the collected definition: {missing}')
    return selected


def requires_network_binding(test, config):
    options = test.get('options')
    if not isinstance(options, dict):
        return False
    requires = options.get('requires')
    if isinstance(requires, dict):
        for value in requires.values():
            source = value if isinstance(value, str) else value.get('source') if isinstance(value, dict) else None
            required = value.get('required', True) if isinstance(value, dict) else True
            if source == 'network' and required is not False:
                return True
    network = options.get('network')
    if isinstance(network, dict) and (
            network.get('scope') or 'environment' in network):
        return True
    snapshot = config.get('workspaceSnapshot')
    environment = snapshot.get('networkEnvironment') if isinstance(snapshot, dict) else None
    return isinstance(environment, dict) and bool(
        environment.get('hostsOverrides') or environment.get('requestHeaderOverrides'))


def network_required_devices(devices, coverage_targets, manifest, config):
    result = []
    for device_id, target in zip(devices, coverage_targets):
        for test in manifest:
            options = test.get('options')
            if not isinstance(options, dict):
                continue
            platforms = options.get('platforms')
            runtime_kinds = options.get('runtimeKinds')
            applies = (
                (not isinstance(platforms, list) or not platforms or target['platform'] in platforms)
                and (not isinstance(runtime_kinds, list) or not runtime_kinds
                     or target['runtimeKind'] in runtime_kinds)
            )
            if applies and requires_network_binding(test, config):
                result.append(device_id)
                break
    return result


def run_verdict_exit(verdict):
    if (not isinstance(verdict, dict)
            or not isinstance(verdict.get('exitCode'), int)
            or isinstance(verdict['exitCode'], bool)):
        raise ValueError('Engine did not return the sealed run verdict')
    if verdict['exitCode'] == 0:
        return 0
    if 'cancelled' in verdict.get('flags', []):
        return 130
    if verdict.get('headline') in ('fail', 'flaky'):
        return 1
    return 69


def collect_and_run(engine, entries, devices, output, config, receipt, test_ids=None):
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
    if test_ids is not None:
        config = {**config, 'run': {'testIds': test_ids}}
    collected = engine.call('case.collect', {'entryPoints': entries, 'config': config})
    if not isinstance(collected, dict) or not isinstance(collected.get('definitionHash'), str) or not collected['definitionHash']:
        raise ValueError('Engine did not return the collected Lab definition')
    if test_ids is not None and not set(test_ids).issubset(test['testId'] for test in collected['manifest']):
        missing = sorted(set(test_ids) - {test['testId'] for test in collected['manifest']})
        available = [test['testId'] for test in collected['manifest']]
        raise ValueError(f'The selected Lab test IDs are not in the collected definition: {missing}; available: {available}')
    definition = collected['definitionHash']
    manifest = selected_manifest(collected, test_ids)
    network_devices = network_required_devices(devices, coverage_targets, manifest, config)
    receipt['lifecycle']['networkRequiredDevices'] = network_devices
    network_sessions = start_network_sessions(engine, output, receipt, network_devices, definition)
    intent = {'definitionHash': definition, 'deviceIds': devices, 'kind': 'draft',
              'coverageTargets': coverage_targets,
              'networkSessions': network_sessions,
              'startRequestId': f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}', 'state': 'starting'}
    receipt['lifecycle']['run'] = intent
    try:
        write_receipt(output, receipt)
    except OSError:
        intent['state'] = 'not_started'
        raise
    try:
        value = engine.call('run.start', {'definitionHash': definition, 'deviceIds': devices,
                                         'kind': 'draft', 'coverageTargets': coverage_targets,
                                         'networkSessions': network_sessions}, intent['startRequestId'])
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
        try:
            value = read_run(engine.call('run.status', {'runId': intent['runId']}), engine, intent)
        except (RPCError, ValueError, OSError) as error:
            intent['state'] = 'observation_lost'
            intent['observationError'] = {
                'code': getattr(error, 'code', 'LAB_RUN_STATUS_INVALID'),
                'unknown': getattr(error, 'unknown', False),
            }
            receipt['lifecycle']['state'] = 'observation_lost'
            write_receipt(output, receipt)
            raise RunObservationError(intent['runId'], value, error) from error
        write_receipt(output, receipt)
    verdict = value.get('verdict')
    return run_verdict_exit(verdict)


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
    parser.add_argument('--filter-file', type=Path,
                        help='JSON array of exact test IDs to select from the collected entries')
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
        test_ids = None
        if args.filter_file is not None:
            test_ids = json.loads(args.filter_file.read_text())
            if (not isinstance(test_ids, list) or not test_ids
                    or any(not isinstance(test_id, str) or not test_id for test_id in test_ids)
                    or len(test_ids) != len(set(test_ids))):
                raise ValueError('Lab filter must contain a nonempty list of unique test IDs')
        output = args.output.resolve()
        engine = Engine(args.engine_socket, args.workspace)
        return prepared(engine, args.host_origin, args.device,
                        assignments(args.lan_origin, lan_origin), assignments(args.device_port, int), output,
                        lambda path, config, receipt: collect_and_run(engine, args.entry_point, args.device,
                                                                      path, config, receipt, test_ids),
                        settle_timeout=args.settle_timeout, tls_fixture_receipt=args.tls_fixture_receipt)
    except RunObservationError as error:
        parser.exit(75, str(error) + '\n')
    except (InterruptedError, KeyboardInterrupt) as error:
        parser.exit(130, str(error) + '\n')
    except (ValueError, RPCError, RuntimeError, OSError) as error:
        parser.exit(1, str(error) + '\n')
    finally:
        signal.signal(signal.SIGTERM, previous_signal)


if __name__ == '__main__':
    raise SystemExit(main())
