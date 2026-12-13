// The single source of truth for the film's timing, shared by the three.js
// scenes (browser) and the audio synthesizer and renderer (Node). Every time
// is in seconds. 120 BPM in 4/4: one beat is 0.5 s, one bar is 2 s, and
// every scene boundary falls on a bar line.

export const VIDEO = {
  width: 1920,
  height: 1080,
  fps: 60,
  duration: 64,
  bpm: 120,
  sampleRate: 48000,
  brand: '#1984FC',
};

export const BEAT = 60 / VIDEO.bpm;
export const BAR = BEAT * 4;

// Scenes in order, back to back, covering [0, VIDEO.duration).
export const SCENES = [
  { id: 'intro', start: 0, end: 4 },       // a cursor in the dark types `ssh sshyard`
  { id: 'logo', start: 4, end: 10 },       // the arch logo is drawn in light, name and tagline
  { id: 'native', start: 10, end: 16 },    // one native app on macOS, Windows and Linux
  { id: 'terminal', start: 16, end: 24 },  // tabs, split panes, true colour, many protocols
  { id: 'files', start: 24, end: 30 },     // SFTP beside the terminal, server-to-server copy
  { id: 'ai', start: 30, end: 38 },        // an AI assistant for every host, agents via MCP / Skill
  { id: 'workspace', start: 38, end: 44 }, // system monitor, Docker, tmux as draggable panes
  { id: 'security', start: 44, end: 50 },  // local encrypted secrets, end-to-end encrypted backups
  { id: 'network', start: 50, end: 54 },   // jump hosts, proxies, port forwarding
  { id: 'finale', start: 54, end: 64 },    // logo, tagline, platforms, languages, link; fade out
];

// Music sections the synthesizer follows.
//   0-4   intro:  low drone, filtered pulse, no drums
//   4-10  build:  pad and arpeggio enter, filter opens, riser into 10
//   10-50 main:   four-on-the-floor kick, clap on 2 and 4, 16th hats, sub bass,
//                 side-chained pad, plucked arpeggio; chords Am F C G, one per bar
//   50-54 lift:   drums thin out, riser into 54
//   54-62 finale: full arrangement once more, then a held Am(add9) chord
//   62-64 tail:   reverb tail and fade to silence at 64
export const MUSIC = {
  key: 'A minor',
  progression: ['Am', 'F', 'C', 'G'],
  sections: [
    { id: 'intro', start: 0, end: 4 },
    { id: 'build', start: 4, end: 10 },
    { id: 'main', start: 10, end: 50 },
    { id: 'lift', start: 50, end: 54 },
    { id: 'finale', start: 54, end: 62 },
    { id: 'tail', start: 62, end: 64 },
  ],
};

// The command typed in the intro, one keystroke per character.
export const INTRO_COMMAND = 'ssh sshyard';
export const INTRO_TYPING = { start: 0.9, step: 0.11 }; // key i lands at start + i * step

// Sound effects. The visuals must put a matching event on each cue's time.
//   key      one keystroke (soft mechanical click)
//   enter    the Return key, a heavier click
//   glitch   short digital stutter
//   riser    noise/pitch sweep that ends at t + len
//   impact   deep hit with sub drop and a long tail
//   whoosh   airy pass, for a camera move or a panel flying in
//   swipe    short whoosh, for a scene transition
//   ping     bright UI blip, for a label or chip appearing
//   data     quick granular data chatter (len seconds)
//   lock     metallic latch click
//   shimmer  high glassy sparkle (len seconds)
export const CUES = [
  ...[...INTRO_COMMAND].map((_, i) => ({ t: +(INTRO_TYPING.start + i * INTRO_TYPING.step).toFixed(3), type: 'key' })),
  { t: 2.4, type: 'enter' },
  { t: 2.5, type: 'glitch' },
  { t: 2.0, type: 'riser', len: 2.0 },
  { t: 4.0, type: 'impact' },
  { t: 4.0, type: 'shimmer', len: 2.5 },
  { t: 6.5, type: 'ping' },
  { t: 8.0, type: 'riser', len: 2.0 },
  { t: 10.0, type: 'impact' },
  { t: 10.0, type: 'whoosh' },
  { t: 11.0, type: 'ping' },
  { t: 11.5, type: 'ping' },
  { t: 12.0, type: 'ping' },
  { t: 16.0, type: 'swipe' },
  { t: 16.3, type: 'whoosh' },
  { t: 18.0, type: 'glitch' },
  { t: 19.0, type: 'ping' },
  { t: 20.0, type: 'ping' },
  { t: 21.0, type: 'ping' },
  { t: 24.0, type: 'swipe' },
  { t: 25.0, type: 'whoosh' },
  { t: 26.0, type: 'data', len: 2.0 },
  { t: 30.0, type: 'swipe' },
  { t: 30.5, type: 'shimmer', len: 1.5 },
  { t: 32.0, type: 'data', len: 1.5 },
  { t: 34.0, type: 'ping' },
  { t: 36.0, type: 'ping' },
  { t: 38.0, type: 'swipe' },
  { t: 38.5, type: 'whoosh' },
  { t: 40.0, type: 'ping' },
  { t: 41.0, type: 'ping' },
  { t: 42.0, type: 'ping' },
  { t: 44.0, type: 'swipe' },
  { t: 45.0, type: 'lock' },
  { t: 46.0, type: 'data', len: 1.5 },
  { t: 48.0, type: 'lock' },
  { t: 50.0, type: 'swipe' },
  { t: 50.5, type: 'data', len: 1.0 },
  { t: 52.0, type: 'riser', len: 2.0 },
  { t: 54.0, type: 'impact' },
  { t: 54.0, type: 'shimmer', len: 3.0 },
  { t: 57.0, type: 'ping' },
  { t: 59.0, type: 'ping' },
].sort((a, b) => a.t - b.t);

// On-screen text. No voice-over. Both films use the same timing; only the
// strings differ. Every string is set in Source Han Sans (思源黑体), which
// covers Latin and CJK. Keys map to scenes; the scene decides placement.
export const TEXT = {
  en: {
    logo: { name: 'SSHYard', tagline: 'SSH, SFTP and AI, in one native app' },
    native: {
      title: 'Truly native',
      sub: 'No webview. One app for every desktop.',
      platforms: ['macOS', 'Windows', 'Linux'],
    },
    terminal: {
      title: 'A terminal built for the whole day',
      points: ['Tabs and split panes', 'True colour, tmux and vim', 'SSH · Telnet · Serial · RDP · Local'],
    },
    files: {
      title: 'Files, right beside the shell',
      points: ['SFTP that follows your terminal', 'Server to server, by drag and drop'],
    },
    ai: {
      title: 'An AI assistant for every host',
      points: ['Runs commands, edits files, with your review', 'Claude Code, Codex and more', 'Open API · MCP · Skill'],
    },
    workspace: {
      title: 'Everything is a pane',
      points: ['System monitor', 'Docker', 'tmux', 'Snippets', 'Broadcast'],
    },
    security: {
      title: 'Your secrets stay yours',
      points: ['Locally encrypted credentials', 'End-to-end encrypted backups'],
      targets: ['WebDAV', 'S3', 'GitHub Gist', 'iCloud Drive'],
    },
    network: {
      title: 'Any route to any server',
      points: ['Jump hosts', 'HTTP / SOCKS5 proxies', 'Port forwarding'],
      nodes: ['This computer', 'Jump host', 'Proxy', 'Server'],
    },
    finale: {
      name: 'SSHYard',
      tagline: 'SSH, SFTP and AI, in one native app',
      platforms: 'macOS · Windows · Linux',
      meta: 'Free and open source',
      link: 'github.com/Licoy/sshyard',
    },
  },
  zh: {
    logo: { name: 'SSHYard', tagline: 'SSH、SFTP 与 AI，尽在一个原生应用' },
    native: {
      title: '真正的原生应用',
      sub: '不套网页外壳，一个应用覆盖所有桌面',
      platforms: ['macOS', 'Windows', 'Linux'],
    },
    terminal: {
      title: '为一整天的服务器工作而生的终端',
      points: ['多标签与分屏', '真彩色，tmux、vim 流畅运行', 'SSH · Telnet · 串口 · RDP · 本地终端'],
    },
    files: {
      title: '文件就在终端旁边',
      points: ['SFTP 跟随终端当前目录', '服务器之间直接拖放互传'],
    },
    ai: {
      title: '每台主机都有自己的 AI 助手',
      points: ['执行命令、编辑文件，由你审核', '支持 Claude Code、Codex 等智能体', '开放 API · MCP · Skill'],
    },
    workspace: {
      title: '一切皆窗格',
      points: ['系统监控', 'Docker', 'tmux', '快捷指令', '广播指令'],
    },
    security: {
      title: '你的密钥只属于你',
      points: ['凭据本地加密存储', '端到端加密备份'],
      targets: ['WebDAV', 'S3', 'GitHub Gist', 'iCloud 云盘'],
    },
    network: {
      title: '任何路径，直达任何服务器',
      points: ['跳板机', 'HTTP / SOCKS5 代理', '端口转发'],
      nodes: ['本机', '跳板机', '代理', '服务器'],
    },
    finale: {
      name: 'SSHYard',
      tagline: 'SSH、SFTP 与 AI，尽在一个原生应用',
      platforms: 'macOS · Windows · Linux',
      meta: '免费开源',
      link: 'github.com/Licoy/sshyard',
    },
  },
};

export const LANGS = Object.keys(TEXT);
