import Foundation
import Vision
let data = FileHandle.standardInput.readDataToEndOfFile()
let request = VNDetectBarcodesRequest()
request.symbologies = [.qr]
try VNImageRequestHandler(data:data).perform([request])
guard let rows=request.results,rows.count==1,let payload=rows[0].payloadStringValue else {exit(1)}
print(payload)
