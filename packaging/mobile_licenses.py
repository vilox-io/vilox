"""Read the mobile dependency inventory from the pinned executor module."""
from device_runtime import load
from device_source import device_root


def collect(root, output, cache):
    return load(device_root(), 'mobile_licenses').collect(root, output, cache)
