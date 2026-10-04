# Benchmarks

`npm run benchmark:locator` measures Locator selection and codegen over a
deterministic 10,000-node normalized tree. It reports local throughput and does
not impose a timing gate on shared CI hardware. Device observation latency is
measured separately from real run events because native tree collection and
host-side Locator evaluation have different performance boundaries.
