import Foundation
import Network
import Security

// One owner, one TLS connection, one hello; a failed/lost connection is never
// retried with the old capture token. There is no phone-side proxy or IP stack.
final class PacketCarrier {
  private struct Hello: Encodable {
    let version = 1
    let owner: NativeNetworkCaptureOwner
    let planHash: String
    let token: String
  }
  private struct Acknowledgement: Decodable {
    let version: Int
    let accepted: Bool
    let owner: NativeNetworkCaptureOwner
    let planHash: String
    let mtu: Int
  }
  let queue: DispatchQueue
  private let connection: NWConnection
  private let packetMTU: Int
  private var stopped = false
  private var cancelled = false
  private var inFlight = 0
  private var closeWaiters: [() -> Void] = []
  private var ready: ((Result<Void, Error>) -> Void)?
  private var failure: ((Error) -> Void)?

  init(plan: IOSPacketTunnelPlan, queue: DispatchQueue) throws {
    self.queue = queue
    packetMTU = Int(plan.mtu)
    let endpoint = try Self.endpoint(plan.carrierAddress)
    let tls = NWProtocolTLS.Options()
    sec_protocol_options_set_min_tls_protocol_version(tls.securityProtocolOptions, .TLSv13)
    sec_protocol_options_set_max_tls_protocol_version(tls.securityProtocolOptions, .TLSv13)
    sec_protocol_options_add_tls_application_protocol(tls.securityProtocolOptions, "vilox-ip-v1")
    let pin = plan.carrierTLS.serverSPKISHA256
    sec_protocol_options_set_verify_block(tls.securityProtocolOptions, { _, trust, complete in
      let reference = sec_trust_copy_ref(trust).takeRetainedValue()
      guard let chain = SecTrustCopyCertificateChain(reference) as? [SecCertificate], let leaf = chain.first,
            let spki = try? Self.subjectPublicKeyInfo(SecCertificateCopyData(leaf) as Data) else {
        complete(false); return
      }
      complete(PacketCapture.sha256(spki) == pin)
    }, queue)
    let parameters = NWParameters(tls: tls, tcp: NWProtocolTCP.Options())
    connection = NWConnection(host: NWEndpoint.Host(endpoint.0), port: endpoint.1, using: parameters)
  }

  func authenticate(owner: NativeNetworkCaptureOwner, planHash: String, token: String,
                    failure: @escaping (Error) -> Void, completion: @escaping (Result<Void, Error>) -> Void) {
    dispatchPrecondition(condition: .onQueue(queue))
    self.failure = failure
    ready = completion
    connection.stateUpdateHandler = { [self] state in
      switch state {
      case .ready:
        guard !stopped else { return }
        guard let metadata = connection.metadata(definition: NWProtocolTLS.definition) as? NWProtocolTLS.Metadata,
              let negotiated = sec_protocol_metadata_get_negotiated_protocol(metadata.securityProtocolMetadata),
              String(cString: negotiated) == "vilox-ip-v1" else {
          fail(ViloxError.invalid("IOS_PACKET_TLS_ALPN_MISMATCH")); return
        }
        do {
          try sendFrame(PacketCapture.bytes(Hello(owner: owner, planHash: planHash, token: token))) { result in
            switch result {
            case .failure(let error): self.fail(error)
            case .success:
              self.readFrame(maximum: 16384) { result in
                do {
                  let ack = try JSONDecoder().decode(Acknowledgement.self, from: result.get())
                  guard ack.version == 1, ack.accepted, ack.planHash == planHash,
                        try PacketCapture.same(ack.owner, owner), ack.mtu == self.packetMTU else {
                    throw ViloxError.invalid("IOS_PACKET_OWNER_ACK_INVALID")
                  }
                  let callback = self.ready; self.ready = nil; callback?(.success(()))
                } catch { self.fail(error) }
              }
            }
          }
        } catch { fail(error) }
      case .failed(let error): fail(error)
      case .cancelled:
        cancelled = true
        finishClose()
      default: break
      }
    }
    connection.start(queue: queue)
  }

  func sendPacket(_ data: Data, completion: @escaping (Result<Void, Error>) -> Void) throws {
    _ = try PacketCapture.family(data, maximum: packetMTU)
    try sendFrame(data, completion: completion)
  }
  func receivePacket(_ completion: @escaping (Result<Data, Error>) -> Void) {
    readFrame(maximum: packetMTU) { result in
      do {
        let packet = try result.get()
        _ = try PacketCapture.family(packet, maximum: self.packetMTU)
        completion(.success(packet))
      } catch { completion(.failure(error)) }
    }
  }
  func close(_ completion: @escaping () -> Void) {
    dispatchPrecondition(condition: .onQueue(queue))
    closeWaiters.append(completion)
    stopped = true
    ready = nil
    failure = nil
    connection.cancel()
    finishClose()
  }
  private func finishClose() {
    guard stopped, cancelled, inFlight == 0 else { return }
    connection.stateUpdateHandler = nil
    let callbacks = closeWaiters; closeWaiters.removeAll()
    callbacks.forEach { $0() }
  }
  private func fail(_ error: Error) {
    guard !stopped else { return }
    let callback = ready; ready = nil
    if let callback { callback(.failure(error)) } else { failure?(error) }
  }
  private func sendFrame(_ data: Data, completion: @escaping (Result<Void, Error>) -> Void) throws {
    dispatchPrecondition(condition: .onQueue(queue))
    guard !stopped, !data.isEmpty, data.count <= 16384 else { throw ViloxError.invalid("IOS_PACKET_CARRIER_CLOSED") }
    let count = UInt32(data.count)
    var bytes = Data([UInt8((count >> 24) & 255), UInt8((count >> 16) & 255), UInt8((count >> 8) & 255), UInt8(count & 255)])
    bytes.append(data)
    inFlight += 1
    connection.send(content: bytes, completion: .contentProcessed { [self] error in
      inFlight -= 1
      if !stopped { completion(error.map { .failure($0) } ?? .success(())) }
      finishClose()
    })
  }
  private func readFrame(maximum: Int, completion: @escaping (Result<Data, Error>) -> Void) {
    readExactly(4) { result in
      do {
        let prefix = try result.get()
        let count = prefix.reduce(0) { $0 * 256 + Int($1) }
        guard count > 0, count <= maximum else { throw ViloxError.invalid("IOS_PACKET_FRAME_LENGTH_INVALID") }
        self.readExactly(count, completion: completion)
      } catch { completion(.failure(error)) }
    }
  }
  private func readExactly(_ count: Int, accumulated: Data = Data(), completion: @escaping (Result<Data, Error>) -> Void) {
    dispatchPrecondition(condition: .onQueue(queue))
    guard !stopped else { return }
    inFlight += 1
    connection.receive(minimumIncompleteLength: 1, maximumLength: count - accumulated.count) { [self] bytes, _, complete, error in
      inFlight -= 1
      guard !stopped else { finishClose(); return }
      var data = accumulated
      if let bytes { data.append(bytes) }
      if let error { completion(.failure(error)) }
      else if data.count == count { completion(.success(data)) }
      else if complete { completion(.failure(ViloxError.invalid("IOS_PACKET_CARRIER_EOF"))) }
      else { readExactly(count, accumulated: data, completion: completion) }
      finishClose()
    }
  }
  private static func endpoint(_ value: String) throws -> (String, NWEndpoint.Port) {
    let host: String, port: String
    if value.hasPrefix("["), let end = value.firstIndex(of: "]"), value.index(after: end) < value.endIndex,
       value[value.index(after: end)] == ":" {
      host = String(value[value.index(after: value.startIndex)..<end]); port = String(value[value.index(end, offsetBy: 2)...])
    } else if let separator = value.lastIndex(of: ":") {
      host = String(value[..<separator]); port = String(value[value.index(after: separator)...])
    } else { throw ViloxError.invalid("IOS_PACKET_LITERAL_ENDPOINT_REQUIRED") }
    guard IPv4Address(host) != nil || IPv6Address(host) != nil, let numeric = UInt16(port), numeric != 0,
          let endpoint = NWEndpoint.Port(rawValue: numeric) else { throw ViloxError.invalid("IOS_PACKET_LITERAL_ENDPOINT_REQUIRED") }
    return (host, endpoint)
  }

  // Hash the certificate's DER SubjectPublicKeyInfo, not SecKey's RSA/EC raw
  // representation. That is the same SPKI byte string crypto/x509 publishes.
  private static func subjectPublicKeyInfo(_ certificate: Data) throws -> Data {
    struct Element { let tag: UInt8; let full: Range<Int>; let body: Range<Int> }
    func element(_ offset: Int, limit: Int) throws -> Element {
      guard offset >= 0, offset + 2 <= limit, limit <= certificate.count else { throw ViloxError.invalid("IOS_PACKET_CERTIFICATE_DER") }
      let tag = certificate[offset]
      var cursor = offset + 2
      var length = Int(certificate[offset + 1])
      if length & 128 != 0 {
        let count = length & 127
        guard count > 0, count <= 4, cursor + count <= limit else { throw ViloxError.invalid("IOS_PACKET_CERTIFICATE_DER") }
        length = 0
        for byte in certificate[cursor..<(cursor + count)] { length = length * 256 + Int(byte) }
        cursor += count
      }
      guard length >= 0, cursor + length <= limit else { throw ViloxError.invalid("IOS_PACKET_CERTIFICATE_DER") }
      return Element(tag: tag, full: offset..<(cursor + length), body: cursor..<(cursor + length))
    }
    let sequence = try element(0, limit: certificate.count)
    guard sequence.tag == 0x30, sequence.full.upperBound == certificate.count else { throw ViloxError.invalid("IOS_PACKET_CERTIFICATE_DER") }
    let tbs = try element(sequence.body.lowerBound, limit: sequence.body.upperBound)
    guard tbs.tag == 0x30 else { throw ViloxError.invalid("IOS_PACKET_CERTIFICATE_DER") }
    var offset = tbs.body.lowerBound
    var field = try element(offset, limit: tbs.body.upperBound)
    if field.tag == 0xa0 { offset = field.full.upperBound }
    for _ in 0..<5 { field = try element(offset, limit: tbs.body.upperBound); offset = field.full.upperBound }
    let spki = try element(offset, limit: tbs.body.upperBound)
    guard spki.tag == 0x30 else { throw ViloxError.invalid("IOS_PACKET_CERTIFICATE_SPKI") }
    return certificate.subdata(in: spki.full)
  }
}
