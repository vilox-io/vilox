// A test worker owns its isolated machine-lock namespace; never touch user device leases.
import os from 'node:os';import path from 'node:path';
process.env.MTEST_DEVICE_LOCK_ROOT=path.join(os.tmpdir(),'mtest-test-locks-'+process.pid);
