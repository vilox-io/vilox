package authority

import (
	"bytes"
	"encoding/binary"
	"errors"
	"time"
)

const (
	mp4Timescale     = 90000
	mp4MinFrameDur   = time.Millisecond
	mp4MaxFrameDur   = 500 * time.Millisecond
	mp4DefaultDur    = 33333 * time.Microsecond
	avcNALUnitSPS    = 7
	avcNALUnitPPS    = 8
	avcNALUnitAUD    = 9
	avcNALUnitFiller = 12
)

type mp4H264Sample struct {
	avcc       []byte
	capturedAt time.Time
	key        bool
}

// extractRawParameterSets extracts raw SPS and PPS NAL unit payloads (without
// Annex-B start codes) from an Annex-B byte stream.
func extractRawParameterSets(data []byte) (sps, pps []byte) {
	for _, unit := range splitAnnexBNALUnits(data) {
		if len(unit) == 0 {
			continue
		}
		switch unit[0] & 0x1f {
		case avcNALUnitSPS:
			if len(unit) >= 4 {
				sps = append([]byte(nil), unit...)
			}
		case avcNALUnitPPS:
			pps = append([]byte(nil), unit...)
		}
	}
	return sps, pps
}

// annexBToAVCC converts Annex-B VCL NAL units into 4-byte length-prefixed AVCC
// sample data, skipping parameter sets, access unit delimiters, and filler.
func annexBToAVCC(data []byte) []byte {
	units := splitAnnexBNALUnits(data)
	total := 0
	kept := make([][]byte, 0, len(units))
	for _, unit := range units {
		if len(unit) == 0 {
			continue
		}
		nalType := unit[0] & 0x1f
		if nalType == avcNALUnitSPS || nalType == avcNALUnitPPS || nalType == avcNALUnitAUD || nalType == avcNALUnitFiller {
			continue
		}
		kept = append(kept, unit)
		total += 4 + len(unit)
	}
	if total == 0 {
		return nil
	}
	out := make([]byte, total)
	offset := 0
	for _, unit := range kept {
		binary.BigEndian.PutUint32(out[offset:offset+4], uint32(len(unit)))
		offset += 4
		copy(out[offset:], unit)
		offset += len(unit)
	}
	return out
}

func splitAnnexBNALUnits(data []byte) [][]byte {
	starts := make([]int, 0, 4)
	for i := 0; i+3 < len(data); {
		if data[i] == 0 && data[i+1] == 0 && data[i+2] == 1 {
			starts = append(starts, i)
			i += 3
		} else if i+4 < len(data) && data[i] == 0 && data[i+1] == 0 && data[i+2] == 0 && data[i+3] == 1 {
			starts = append(starts, i)
			i += 4
		} else {
			i++
		}
	}
	units := make([][]byte, 0, len(starts))
	for idx, start := range starts {
		prefix := 4
		if data[start+2] == 1 {
			prefix = 3
		}
		end := len(data)
		if idx+1 < len(starts) {
			end = starts[idx+1]
		}
		if start+prefix < end {
			units = append(units, data[start+prefix:end])
		}
	}
	return units
}

// muxH264MP4 builds a Fast-Start (ftyp + moov + mdat) ISO BMFF MP4 container
// from already-encoded H.264 AVCC samples without transcoding.
func muxH264MP4(width, height int, sps, pps []byte, samples []mp4H264Sample) ([]byte, time.Duration, error) {
	if width <= 0 || height <= 0 {
		return nil, 0, errors.New("MP4_INVALID_DIMENSIONS")
	}
	if len(sps) < 4 || len(pps) == 0 {
		return nil, 0, errors.New("MP4_MISSING_PARAMETER_SETS")
	}
	if len(samples) == 0 {
		return nil, 0, errors.New("MP4_NO_SAMPLES")
	}

	deltas := make([]uint32, len(samples))
	var totalTicks uint64
	lastDelta := durationToTicks(mp4DefaultDur)
	for i := range samples {
		var dur time.Duration
		if i+1 < len(samples) {
			dur = samples[i+1].capturedAt.Sub(samples[i].capturedAt)
			if dur < mp4MinFrameDur {
				dur = mp4MinFrameDur
			} else if dur > mp4MaxFrameDur {
				dur = mp4MaxFrameDur
			}
			lastDelta = durationToTicks(dur)
			deltas[i] = lastDelta
		} else {
			deltas[i] = lastDelta
		}
		totalTicks += uint64(deltas[i])
	}

	mdatPayloadSize := 0
	for _, s := range samples {
		mdatPayloadSize += len(s.avcc)
	}

	ftyp := buildFtypBox()
	// Build moov once with zero chunk offset to measure its exact size, then
	// rebuild with the real mdat payload offset (ftyp + moov + 8-byte mdat header).
	moovMeasure := buildMoovBox(uint32(width), uint32(height), sps, pps, samples, deltas, totalTicks, 0)
	mdatDataOffset := uint64(len(ftyp) + len(moovMeasure) + 8)
	moov := buildMoovBox(uint32(width), uint32(height), sps, pps, samples, deltas, totalTicks, mdatDataOffset)

	var out bytes.Buffer
	out.Grow(len(ftyp) + len(moov) + 8 + mdatPayloadSize)
	out.Write(ftyp)
	out.Write(moov)
	writeBoxHeader(&out, "mdat", uint32(8+mdatPayloadSize))
	for _, s := range samples {
		out.Write(s.avcc)
	}

	duration := time.Duration(totalTicks) * time.Second / mp4Timescale
	return out.Bytes(), duration, nil
}

func durationToTicks(d time.Duration) uint32 {
	ticks := uint64(d) * mp4Timescale / uint64(time.Second)
	if ticks == 0 {
		return 1
	}
	return uint32(ticks)
}

func writeBoxHeader(buf *bytes.Buffer, boxType string, size uint32) {
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[0:4], size)
	copy(hdr[4:8], boxType)
	buf.Write(hdr[:])
}

func wrapBox(boxType string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], boxType)
	copy(out[8:], payload)
	return out
}

func wrapFullBox(boxType string, version byte, flags uint32, payload []byte) []byte {
	out := make([]byte, 12+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], boxType)
	out[8] = version
	out[9] = byte(flags >> 16)
	out[10] = byte(flags >> 8)
	out[11] = byte(flags)
	copy(out[12:], payload)
	return out
}

func buildFtypBox() []byte {
	var b bytes.Buffer
	b.WriteString("isom")
	_ = binary.Write(&b, binary.BigEndian, uint32(0x200))
	b.WriteString("isomiso2avc1mp41")
	return wrapBox("ftyp", b.Bytes())
}

func buildMoovBox(width, height uint32, sps, pps []byte, samples []mp4H264Sample, deltas []uint32, totalTicks uint64, mdatDataOffset uint64) []byte {
	mvhd := buildMvhdBox(totalTicks)
	trak := buildTrakBox(width, height, sps, pps, samples, deltas, totalTicks, mdatDataOffset)
	var b bytes.Buffer
	b.Write(mvhd)
	b.Write(trak)
	return wrapBox("moov", b.Bytes())
}

func buildMvhdBox(duration uint64) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // creation_time
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // modification_time
	_ = binary.Write(&b, binary.BigEndian, uint32(mp4Timescale))
	_ = binary.Write(&b, binary.BigEndian, uint32(duration))
	_ = binary.Write(&b, binary.BigEndian, uint32(0x00010000)) // rate 1.0
	_ = binary.Write(&b, binary.BigEndian, uint16(0x0100))     // volume 1.0
	b.Write(make([]byte, 10))                                  // reserved
	writeUnityMatrix(&b)
	b.Write(make([]byte, 24))                         // pre_defined
	_ = binary.Write(&b, binary.BigEndian, uint32(2)) // next_track_ID
	return wrapFullBox("mvhd", 0, 0, b.Bytes())
}

func buildTrakBox(width, height uint32, sps, pps []byte, samples []mp4H264Sample, deltas []uint32, totalTicks uint64, mdatDataOffset uint64) []byte {
	tkhd := buildTkhdBox(width, height, totalTicks)
	mdia := buildMdiaBox(width, height, sps, pps, samples, deltas, totalTicks, mdatDataOffset)
	var b bytes.Buffer
	b.Write(tkhd)
	b.Write(mdia)
	return wrapBox("trak", b.Bytes())
}

func buildTkhdBox(width, height uint32, duration uint64) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // creation_time
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // modification_time
	_ = binary.Write(&b, binary.BigEndian, uint32(1)) // track_ID
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // reserved
	_ = binary.Write(&b, binary.BigEndian, uint32(duration))
	b.Write(make([]byte, 8))                          // reserved
	_ = binary.Write(&b, binary.BigEndian, uint16(0)) // layer
	_ = binary.Write(&b, binary.BigEndian, uint16(0)) // alternate_group
	_ = binary.Write(&b, binary.BigEndian, uint16(0)) // volume
	_ = binary.Write(&b, binary.BigEndian, uint16(0)) // reserved
	writeUnityMatrix(&b)
	_ = binary.Write(&b, binary.BigEndian, width<<16)
	_ = binary.Write(&b, binary.BigEndian, height<<16)
	// flags: track_enabled | track_in_movie
	return wrapFullBox("tkhd", 0, 0x000003, b.Bytes())
}

func buildMdiaBox(width, height uint32, sps, pps []byte, samples []mp4H264Sample, deltas []uint32, totalTicks uint64, mdatDataOffset uint64) []byte {
	mdhd := buildMdhdBox(totalTicks)
	hdlr := buildHdlrBox()
	minf := buildMinfBox(width, height, sps, pps, samples, deltas, mdatDataOffset)
	var b bytes.Buffer
	b.Write(mdhd)
	b.Write(hdlr)
	b.Write(minf)
	return wrapBox("mdia", b.Bytes())
}

func buildMdhdBox(duration uint64) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0))
	_ = binary.Write(&b, binary.BigEndian, uint32(0))
	_ = binary.Write(&b, binary.BigEndian, uint32(mp4Timescale))
	_ = binary.Write(&b, binary.BigEndian, uint32(duration))
	_ = binary.Write(&b, binary.BigEndian, uint16(0x55c4)) // und
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	return wrapFullBox("mdhd", 0, 0, b.Bytes())
}

func buildHdlrBox() []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // pre_defined
	b.WriteString("vide")
	b.Write(make([]byte, 12)) // reserved
	b.WriteString("VideoHandler\x00")
	return wrapFullBox("hdlr", 0, 0, b.Bytes())
}

func buildMinfBox(width, height uint32, sps, pps []byte, samples []mp4H264Sample, deltas []uint32, mdatDataOffset uint64) []byte {
	vmhd := wrapFullBox("vmhd", 0, 1, make([]byte, 8))
	drefEntry := wrapFullBox("url ", 0, 1, nil)
	var drefBody bytes.Buffer
	_ = binary.Write(&drefBody, binary.BigEndian, uint32(1))
	drefBody.Write(drefEntry)
	dinf := wrapBox("dinf", wrapFullBox("dref", 0, 0, drefBody.Bytes()))
	stbl := buildStblBox(width, height, sps, pps, samples, deltas, mdatDataOffset)
	var b bytes.Buffer
	b.Write(vmhd)
	b.Write(dinf)
	b.Write(stbl)
	return wrapBox("minf", b.Bytes())
}

func buildStblBox(width, height uint32, sps, pps []byte, samples []mp4H264Sample, deltas []uint32, mdatDataOffset uint64) []byte {
	stsd := buildStsdBox(width, height, sps, pps)
	stts := buildSttsBox(deltas)
	stss := buildStssBox(samples)
	stsc := buildStscBox(uint32(len(samples)))
	stsz := buildStszBox(samples)
	stco := buildStcoBox(mdatDataOffset)
	var b bytes.Buffer
	b.Write(stsd)
	b.Write(stts)
	if len(stss) > 0 {
		b.Write(stss)
	}
	b.Write(stsc)
	b.Write(stsz)
	b.Write(stco)
	return wrapBox("stbl", b.Bytes())
}

func buildStsdBox(width, height uint32, sps, pps []byte) []byte {
	avcC := buildAvcCBox(sps, pps)
	var avc1 bytes.Buffer
	avc1.Write(make([]byte, 6))                          // reserved
	_ = binary.Write(&avc1, binary.BigEndian, uint16(1)) // data_reference_index
	avc1.Write(make([]byte, 16))                         // pre_defined + reserved
	_ = binary.Write(&avc1, binary.BigEndian, uint16(width))
	_ = binary.Write(&avc1, binary.BigEndian, uint16(height))
	_ = binary.Write(&avc1, binary.BigEndian, uint32(0x00480000)) // horizresolution 72 dpi
	_ = binary.Write(&avc1, binary.BigEndian, uint32(0x00480000)) // vertresolution 72 dpi
	_ = binary.Write(&avc1, binary.BigEndian, uint32(0))          // reserved
	_ = binary.Write(&avc1, binary.BigEndian, uint16(1))          // frame_count
	avc1.Write(make([]byte, 32))                                  // compressorname
	_ = binary.Write(&avc1, binary.BigEndian, uint16(0x0018))     // depth 24
	_ = binary.Write(&avc1, binary.BigEndian, int16(-1))          // pre_defined
	avc1.Write(avcC)

	var body bytes.Buffer
	_ = binary.Write(&body, binary.BigEndian, uint32(1))
	body.Write(wrapBox("avc1", avc1.Bytes()))
	return wrapFullBox("stsd", 0, 0, body.Bytes())
}

func buildAvcCBox(sps, pps []byte) []byte {
	var b bytes.Buffer
	b.WriteByte(1)      // configurationVersion
	b.WriteByte(sps[1]) // AVCProfileIndication
	b.WriteByte(sps[2]) // profile_compatibility
	b.WriteByte(sps[3]) // AVCLevelIndication
	b.WriteByte(0xff)   // lengthSizeMinusOne = 3 (4-byte NAL length)
	b.WriteByte(0xe1)   // numOfSequenceParameterSets = 1
	_ = binary.Write(&b, binary.BigEndian, uint16(len(sps)))
	b.Write(sps)
	b.WriteByte(1) // numOfPictureParameterSets = 1
	_ = binary.Write(&b, binary.BigEndian, uint16(len(pps)))
	b.Write(pps)
	return wrapBox("avcC", b.Bytes())
}

func buildSttsBox(deltas []uint32) []byte {
	type run struct {
		count uint32
		delta uint32
	}
	runs := make([]run, 0, len(deltas))
	for _, d := range deltas {
		if len(runs) > 0 && runs[len(runs)-1].delta == d {
			runs[len(runs)-1].count++
		} else {
			runs = append(runs, run{count: 1, delta: d})
		}
	}
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(len(runs)))
	for _, r := range runs {
		_ = binary.Write(&b, binary.BigEndian, r.count)
		_ = binary.Write(&b, binary.BigEndian, r.delta)
	}
	return wrapFullBox("stts", 0, 0, b.Bytes())
}

func buildStssBox(samples []mp4H264Sample) []byte {
	keys := make([]uint32, 0, 16)
	for i, s := range samples {
		if s.key {
			keys = append(keys, uint32(i+1))
		}
	}
	if len(keys) == 0 {
		return nil
	}
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(len(keys)))
	for _, idx := range keys {
		_ = binary.Write(&b, binary.BigEndian, idx)
	}
	return wrapFullBox("stss", 0, 0, b.Bytes())
}

func buildStscBox(sampleCount uint32) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(1)) // entry_count
	_ = binary.Write(&b, binary.BigEndian, uint32(1)) // first_chunk
	_ = binary.Write(&b, binary.BigEndian, sampleCount)
	_ = binary.Write(&b, binary.BigEndian, uint32(1)) // sample_description_index
	return wrapFullBox("stsc", 0, 0, b.Bytes())
}

func buildStszBox(samples []mp4H264Sample) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // sample_size = 0 (variable)
	_ = binary.Write(&b, binary.BigEndian, uint32(len(samples)))
	for _, s := range samples {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(s.avcc)))
	}
	return wrapFullBox("stsz", 0, 0, b.Bytes())
}

func buildStcoBox(offset uint64) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(1))
	if offset > 0xffffffff {
		_ = binary.Write(&b, binary.BigEndian, offset)
		return wrapFullBox("co64", 0, 0, b.Bytes())
	}
	_ = binary.Write(&b, binary.BigEndian, uint32(offset))
	return wrapFullBox("stco", 0, 0, b.Bytes())
}

func writeUnityMatrix(b *bytes.Buffer) {
	matrix := [9]uint32{
		0x00010000, 0, 0,
		0, 0x00010000, 0,
		0, 0, 0x40000000,
	}
	for _, v := range matrix {
		_ = binary.Write(b, binary.BigEndian, v)
	}
}
