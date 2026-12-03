package devicestream

import (
	"regexp"
	"strings"
)

type LogLine struct {
	TS      string `json:"ts"`
	Level   string `json:"level"`
	Tag     string `json:"tag"`
	Message string `json:"message"`
}

var nativeLogLine = regexp.MustCompile(`^(\d{2}-\d{2})\s+(\d{2}:\d{2}:\d{2}\.\d{3})\s+\d+\s+\d+\s+([VDIWEFAS])\s+(?:(\S+)/)?([^:]+?):\s?(.*)$`)
var iosDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
var iosClock = regexp.MustCompile(`^\d{2}:\d{2}:\d{2}\.\d+(?:[+-]\d{2}:?\d{2}|Z)?$`)

func ParseLogLine(platform, line string) (LogLine, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return LogLine{}, false
	}
	switch platform {
	case "android", "harmony":
		match := nativeLogLine.FindStringSubmatch(line)
		if match == nil {
			return LogLine{}, false
		}
		tag := strings.TrimSpace(match[5])
		if tag == "" {
			tag = strings.TrimSpace(match[4])
		}
		return LogLine{TS: match[1] + " " + match[2], Level: logLevel(match[3]), Tag: tag, Message: match[6]}, true
	case "ios":
		fields := strings.Fields(line)
		if len(fields) < 3 || !iosDate.MatchString(fields[0]) || !iosClock.MatchString(fields[1]) {
			return LogLine{}, false
		}
		rest := strings.TrimSpace(strings.Join(fields[2:], " "))
		tag, message := "log", rest
		if index := strings.IndexByte(rest, ' '); index > 0 {
			tag = rest[:index]
			message = strings.TrimSpace(rest[index+1:])
		}
		if index := strings.IndexByte(tag, '['); index > 0 {
			tag = tag[:index]
		}
		return LogLine{TS: fields[0] + " " + fields[1], Level: "info", Tag: tag, Message: message}, true
	default:
		return LogLine{}, false
	}
}

func logLevel(value string) string {
	switch value {
	case "V":
		return "verbose"
	case "D":
		return "debug"
	case "I":
		return "info"
	case "W":
		return "warn"
	case "E":
		return "error"
	case "F":
		return "fatal"
	case "S":
		return "stat"
	case "A":
		return "assert"
	default:
		return "info"
	}
}
