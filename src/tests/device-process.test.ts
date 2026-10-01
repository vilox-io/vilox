import assert from 'node:assert/strict';
import test from 'node:test';
import {runCommand} from '../../packages/device/dist/index.js';

test('command failure with empty stderr retains its exit status without command arguments',async()=>{
 await assert.rejects(runCommand(process.execPath,['-e','process.exit(7)','private-argument']),error=>{
  assert.ok(error instanceof Error);assert.match(error.message,/code=7, signal=none, killed=false; no stderr/);
  assert.ok(!error.message.includes('private-argument'));return true;
 });
});

test('command timeout retains the termination outcome and does not retry',async()=>{
 await assert.rejects(runCommand(process.execPath,['-e','setTimeout(()=>{},60000)'],250),error=>{
  assert.ok(error instanceof Error);assert.match(error.message,/signal=SIGTERM, killed=true; no stderr/);return true;
 });
});

test('command failure preserves bounded stderr with its exit status',async()=>{
 await assert.rejects(runCommand(process.execPath,['-e',"process.stderr.write('reported failure');process.exit(9)"]),/code=9, signal=none, killed=false; reported failure/);
});
