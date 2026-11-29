import test from 'node:test';
import assert from 'node:assert/strict';
import { readStatus } from './main.mjs';

test('every panel read disables daemon startup and preserves snapshot order', async () => {
  const data = { daemon_fresh: true, status: {jobs: [{label:'compile'}], queue: [{label:'first'}, {label:'second'}]}, stop_order:['Browser','Checkpointed jobs'] };
  for (let i = 0; i < 2; i++) {
    const result = await readStatus(async (file, args, options) => {
      assert.equal(file, 'ramroom');
      assert.deepEqual(args, ['status','--json']);
      assert.equal(options.env.RAMROOM_NO_AUTOSTART, '1');
      return {stdout: JSON.stringify(data)};
    });
    assert.deepEqual(result, data);
  }
});
