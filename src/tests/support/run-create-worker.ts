import { readFileSync } from 'node:fs';
import { WorkspaceDatabase } from '../../workspace-db.js';
import { RunRepository } from '../../control/run-repository.js';
const [root, file] = process.argv.slice(2);
if (!root || !file) throw Error('Explicit workspace and request are required');
const db = new WorkspaceDatabase(root);
try { process.stdout.write(new RunRepository(db).create(JSON.parse(readFileSync(file, 'utf8'))).runId); }
finally { db.close(); }
