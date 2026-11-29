import { execFile } from 'node:child_process';
import { promisify } from 'node:util';

export async function readStatus(run = promisify(execFile)) {
  const { stdout } = await run('ramroom', ['status', '--json'], {
    env: { ...process.env, RAMROOM_NO_AUTOSTART: '1' },
    timeout: 5000,
    windowsHide: true,
  });
  return JSON.parse(stdout);
}

export default function activate(orca) {
  orca.panels.handle('status.get', async () => {
    try {
      const snapshot = await readStatus();
      orca.log(JSON.stringify({event:'panel_status', jobs:snapshot.status.jobs?.length ?? 0, queued:snapshot.status.queue?.length ?? 0, fresh:snapshot.daemon_fresh}));
      return snapshot;
    } catch (err) {
      orca.log(`panel_status_error: ${err.message}`);
      throw err;
    }
  });
}
