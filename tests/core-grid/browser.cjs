const { createRequire } = require('node:module');
const path = require('node:path');
const { chromium } = createRequire(path.join(process.env.IR_CORE_ROOT, 'web', 'package.json'))('playwright');
const { createHash } = require('node:crypto');

(async () => {
  let browser, stage = 'launch';
  const account = process.env.IR_SOOP_ACCOUNT_ACCEPTANCE === '1';
  try {
    browser = await chromium.launch({
      channel: 'chrome', headless: !account,
      args: account ? ['--disable-save-password-bubble', '--disable-password-generation'] : [],
    });
    const page = await browser.newPage({ locale: 'en-US' });
    const base = process.env.IR_BROWSER_BASE, id = process.env.IR_BROWSER_ID;
    if (account) {
      // Keep browser traffic on the isolated local Core origin.
      await page.context().route('**/*', route => {
        let origin;
        try { origin = new URL(route.request().url()).origin; } catch { return route.abort(); }
        return origin === base ? route.continue() : route.abort();
      });
    }
    stage = 'login';
    await page.goto(base + '/login');
    await page.getByLabel(/Account name|계정 이름/).fill('owner');
    await page.getByLabel(/Password|비밀번호/).fill(process.env.IR_BROWSER_PASSWORD);
    await page.getByRole('button', { name: /Sign in|로그인/ }).click();
    await page.waitForURL(base + '/', { timeout: 20000 });
    if (!id) {
      if (account) {
        stage = 'account settings';
        await page.goto(base + '/sources/soop?tab=configuration');
        await page.getByLabel(/^SOOP account username\b/i).waitFor({ state: 'visible' });
        await page.getByLabel(/^SOOP account password\b/i).waitFor({ state: 'visible' });
        console.error('Account mode: enter the SOOP account credentials in the local Core settings window and save. The test will continue automatically.');
        const deadline = Date.now() + 10 * 60 * 1000;
        let configured = false;
        while (Date.now() < deadline) {
          if (!browser.isConnected() || page.isClosed()) throw Error();
          try {
            // Core returns only configured flags for secret fields. Never read
            // the form values or inspect the save request.
            const response = await page.request.get(base + '/api/adapters/soop/config');
            if (response.ok()) {
              const flags = (await response.json()).stored?.secrets;
              configured = flags?.account_username?.configured === true &&
                flags?.account_password?.configured === true;
            }
          } catch { /* wait for the local settings page */ }
          if (configured) break;
          await new Promise(resolve => setTimeout(resolve, 1000));
        }
        if (!configured) throw Error();
      }
      stage = 'source selection';
      await page.goto(base + '/new');
      await page.locator('main button').filter({ hasText: /SOOP Live/i }).click();
      stage = 'Grid selection';
      const transport = page.getByRole('combobox', { name: /Transport/i });
      await transport.selectOption({ label: account ? 'SOOP Grid (account)' : 'SOOP Grid (MPEG-TS)' });
      await page.getByLabel(/^Channel\b/).fill(process.env.IR_SOOP_PUBLIC_CHANNEL);
      await page.getByRole('button', { name: /^(Next|다음)$/ }).click();
      stage = 'recording creation';
      const [response] = await Promise.all([
        page.waitForResponse(r => r.url() === base + '/api/recordings' && r.request().method() === 'POST'),
        page.getByRole('button', { name: /^(Start recording|녹화 시작)$/ }).click(),
      ]);
      const rec = await response.json();
      if (response.status() !== 201 || !rec.id) {
        stage += ' HTTP ' + response.status();
        throw Error();
      }
      // Only examine the recording submission. SOOP account inputs are
      // handled separately by Core's settings form.
      const sent = response.request().postDataJSON();
      if (sent.adapter_id !== 'soop' || sent.input?.transport !== (account ? 'grid_account' : 'grid') || sent.title) throw Error();
      console.log(JSON.stringify({ id: rec.id }));
      return;
    }
    stage = 'playback';
    await page.goto(base + '/recordings/' + id);
    const video = page.locator('#vod-player video');
    await video.waitFor({ state: 'visible', timeout: 40000 });
    await page.waitForFunction(() => {
      const v = document.querySelector('#vod-player video');
      return v && v.readyState >= 1 && v.videoWidth > 0 && Number.isFinite(v.duration) && v.duration > 2;
    }, null, { timeout: 40000 });
    await video.evaluate(v => { v.muted = true; return v.play(); });
    await page.waitForFunction(() => {
      const v = document.querySelector('#vod-player video');
      return v && v.currentTime > 0.3 && v.getVideoPlaybackQuality().totalVideoFrames >= 2;
    }, null, { timeout: 40000 });
    const [width, height, duration] = await video.evaluate(v => [v.videoWidth, v.videoHeight, v.duration]);
    stage = 'decoded video resolution';
    const expected = process.env.IR_SOOP_EXPECTED_RESOLUTION;
    if (expected && expected !== width + 'x' + height) throw Error();
    stage = 'seek';
    const target = Math.min(5, duration * 0.65);
    await video.evaluate((v, t) => { v.currentTime = t; }, target);
    await page.waitForFunction(t => {
      const v = document.querySelector('#vod-player video');
      return v && !v.seeking && v.currentTime > t + 0.1;
    }, target, { timeout: 30000 });
    stage = 'original';
    const response = await page.request.get(base + '/api/recordings/' + id + '/original');
    if (response.status() !== 200 || !response.headers()['content-disposition']?.includes(id + '.ts')) throw Error();
    if (createHash('sha256').update(await response.body()).digest('hex') !== process.env.IR_BROWSER_SHA256) throw Error();
    const frames = await video.evaluate(v => v.getVideoPlaybackQuality().totalVideoFrames);
    console.log('Chrome ' + browser.version() + ' decoded ' + width + 'x' + height + ', ' +
      frames + ' frames, duration ' + duration.toFixed(2) + 's, seek ' +
      target.toFixed(1) + 's, original SHA-256 matched');
  } catch {
    console.log('Failed at ' + stage);
    process.exitCode = 1;
  } finally {
    if (browser) await browser.close();
  }
})();
