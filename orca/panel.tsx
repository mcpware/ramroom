import { atom, Button, Heading, plugin, read, set, Stack, Text } from 'orca';

type Job = { id: string; label: string };
type Snapshot = {
  language: string; daemon_fresh: boolean; stop_order: string[];
  status: { jobs: Job[] | null; queue: Job[] | null };
};

const snapshot = atom<Snapshot | null>(null);
const error = atom('');
async function refresh() {
  try {
    set(snapshot, await plugin.request('status.get', {}) as Snapshot);
    set(error, '');
  } catch (err) {
    set(error, String(err));
  }
}

export function setup() { void refresh(); }

export default function Panel() {
  const s = read(snapshot);
  const failure = read(error);
  const msg = { T: (yue: string, en: string) => s?.language === 'yue' ? yue : en };
  const sections = s ? [
    [msg.T('行緊嘅工作', 'Running jobs'), (s.status.jobs ?? []).map(job => job.label || job.id)],
    [msg.T('排緊隊', 'Queue'), (s.status.queue ?? []).map((job, i) => `${i + 1}. ${job.label || job.id}`)],
    [msg.T('就爆嗰陣嘅停嘢次序', 'Emergency stop order'), (s.stop_order ?? []).map((name, i) => `${i + 1}. ${name}`)],
  ] as const : [];
  return <Stack gap="md">
    <Button onPress={() => void refresh()}>{msg.T('更新', 'Refresh')}</Button>
    {failure ? <Text>{failure}</Text> : null}
    {s && !s.daemon_fresh ? <Text>{msg.T('背景程式未有最新讀數。', 'The daemon has no fresh reading.')}</Text> : null}
    {sections.map(([title, rows]) => <Stack key={title} gap="xs">
      <Heading level={2}>{title}</Heading>
      {rows.length ? rows.map((row, i) => <Text key={String(i)}>{row}</Text>) : <Text muted>{msg.T('冇', 'None')}</Text>}
    </Stack>)}
  </Stack>;
}
