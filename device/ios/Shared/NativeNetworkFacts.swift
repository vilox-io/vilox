import Foundation
import Darwin

// The same fresh getifaddrs census is consumed by UI hello and independent
// Agent hello. Neither source borrows another process's cached interface facts.
enum NativeNetworkFacts {
  private enum NetworkInterfacesUnavailable: Error { case unavailable }

  private static func networkInterfaces() throws -> [[String: Any]] {
    var head: UnsafeMutablePointer<ifaddrs>?
    guard getifaddrs(&head) == 0 else { throw NetworkInterfacesUnavailable.unavailable }
    defer { if let head { freeifaddrs(head) } }
    var result: [[String: Any]] = []
    var cursor = head
    while let entry = cursor {
      let interface = entry.pointee
      cursor = interface.ifa_next
      guard interface.ifa_flags & UInt32(IFF_UP) != 0,
            interface.ifa_flags & UInt32(IFF_LOOPBACK) == 0,
            let address = interface.ifa_addr else { continue }
      let family = Int32(address.pointee.sa_family)
      guard family == AF_INET || family == AF_INET6 else { continue }
      let bytes: [UInt8]
      if family == AF_INET {
        var value = UnsafeRawPointer(address).assumingMemoryBound(to: sockaddr_in.self).pointee.sin_addr
        bytes = withUnsafeBytes(of: &value) { Array($0) }
        guard !bytes.allSatisfy({ $0 == 0 }), bytes[0] != 127,
              bytes[0] & 0xf0 != 0xe0, !(bytes[0] == 169 && bytes[1] == 254) else { continue }
      } else {
        let value = UnsafeRawPointer(address).assumingMemoryBound(to: sockaddr_in6.self).pointee
        var raw = value.sin6_addr
        bytes = withUnsafeBytes(of: &raw) { Array($0) }
        // The public address has no zone identifier. Scoped/link-local addresses
        // cannot authorize an endpoint on an unexpressed interface scope.
        guard value.sin6_scope_id == 0, !bytes.allSatisfy({ $0 == 0 }), bytes[0] != 0xff,
              !(bytes[0] == 0xfe && bytes[1] & 0xc0 == 0x80),
              !(bytes.dropLast().allSatisfy({ $0 == 0 }) && bytes.last == 1) else { continue }
      }
      guard let name = interface.ifa_name, let mask = interface.ifa_netmask else { throw NetworkInterfacesUnavailable.unavailable }
      let maskBytes: [UInt8]
      if family == AF_INET {
        var value = UnsafeRawPointer(mask).assumingMemoryBound(to: sockaddr_in.self).pointee.sin_addr
        maskBytes = withUnsafeBytes(of: &value) { Array($0) }
      } else {
        var value = UnsafeRawPointer(mask).assumingMemoryBound(to: sockaddr_in6.self).pointee.sin6_addr
        maskBytes = withUnsafeBytes(of: &value) { Array($0) }
      }
      var prefixLength = 0
      var sawZero = false
      for byte in maskBytes {
        for shift in (0..<8).reversed() {
          if byte & (UInt8(1) << shift) == 0 { sawZero = true }
          else {
            guard !sawZero else { throw NetworkInterfacesUnavailable.unavailable }
            prefixLength += 1
          }
        }
      }
      let textCapacity = Int(INET6_ADDRSTRLEN)
      var text = [CChar](repeating: 0, count: textCapacity)
      let converted = bytes.withUnsafeBytes { raw in
        inet_ntop(family, raw.baseAddress, &text, socklen_t(textCapacity)) != nil
      }
      guard converted else { throw NetworkInterfacesUnavailable.unavailable }
      result.append(["name": String(cString: name), "address": String(cString: text), "prefixLength": prefixLength])
    }
    return result
  }

  static func interfaces() -> [String: Any] {
    do { return ["status": "available", "interfaces": try networkInterfaces()] }
    catch { return ["status": "unavailable", "interfaces": [], "errorCode": "NATIVE_NETWORK_INTERFACES_UNAVAILABLE"] }
  }
}
