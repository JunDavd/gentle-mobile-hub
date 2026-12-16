// Executed by Windows Node. The authenticated URL travels on stdin, not argv.
const fs = require('node:fs');
const cp = require('node:child_process');
const path = require('node:path');
const [action, session, serial, tab] = process.argv.slice(1);

const gpui = path.join(process.env.LOCALAPPDATA, 'Programs/Gentle Shell/gentle-shell-gpui.exe');
if (action === 'close' || action === 'check') {
  if (action === 'close' && tab) {
    const result = cp.spawnSync(gpui, ['--browser', 'close', '--tab', tab, '--json'], {windowsHide: true, timeout: 8000});
    if (result.status !== 0) process.exitCode = 1;
  }
  const root = path.join(process.env.APPDATA, 'gentle-shell-gpui/toolchain/devices');
  const versions = fs.readdirSync(root).filter(s => /^agent-device-\d+\.\d+\.\d+$/.test(s));
  versions.sort((a, b) => b.localeCompare(a, 'en', {numeric: true}));
  const cli = path.join(root, versions[0], 'node_modules/agent-device/bin/agent-device.mjs');
  // Even session list can start the daemon that later handles MCP actions.
  const sdk = 'C:\\Android';
  const env = {...process.env, ANDROID_HOME: sdk, ANDROID_SDK_ROOT: sdk};
  const key = Object.keys(env).find(k => k.toUpperCase() === 'PATH') || 'Path';
  env[key] = [path.dirname(process.execPath), path.join(sdk, 'platform-tools'), path.join(sdk, 'emulator'), env[key]].join(';');
  function agent(...args) {
    return cp.execFileSync(process.execPath, [cli, ...args], {env, windowsHide: true, encoding: 'utf8', timeout: 18000});
  }
  const {sessions} = JSON.parse(agent('session', 'list'));
  if (sessions.some(s => s.name === session)) {
    if (action === 'check') process.exit(2);
    agent('close', '--session', session);
  }
} else {
  const url = new URL(fs.readFileSync(0, 'utf8'));
  const route = '/' + require('node:crypto').randomUUID();
  const timer = setTimeout(() => process.exit(1), 35000);
  async function open() {
    const response = await fetch(url.origin + '/api/devices', {
      headers: {Authorization: 'Bearer ' + url.searchParams.get('token')}, redirect: 'error'
    });
    if (!response.ok || !(await response.text()).includes(JSON.stringify(serial))) process.exit(1);
    let visited = false, acquired = false;
    const server = require('node:http').createServer((req, res) => {
      if (req.url !== route || req.method !== 'GET') return res.writeHead(404).end();
      visited = true;
      server.close();
      if (acquired) clearTimeout(timer);
      res.writeHead(302, {Location: url.href, 'Cache-Control': 'no-store', 'Referrer-Policy': 'no-referrer', Connection: 'close'}).end();

    });
    server.listen(0, '127.0.0.1', () => {
      const entry = 'http://127.0.0.1:' + server.address().port + route;
      cp.execFile(gpui, ['--browser', 'open', entry, '--profile', 'private', '--json'],
        {windowsHide: true, timeout: 30000}, (err, stdout) => {
          if (err) process.exit(1);
          const {ok} = JSON.parse(stdout);
          if (!/^\d+$/.test(ok.tab)) process.exit(1);
          console.log(ok.tab);
          acquired = true;
          if (visited) clearTimeout(timer);
        });
    });
  }
  open().catch(() => process.exit(1));
}
