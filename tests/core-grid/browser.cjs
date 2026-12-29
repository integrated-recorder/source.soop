const { createRequire } = require('node:module');
const path = require('node:path');
const { chromium } = createRequire(path.join(process.env.IR_CORE_ROOT, 'web', 'package.json'))('playwright');
const { createHash } = require('node:crypto');

(async () => {
  let browser, stage = 'launch';
  try {
    browser = await chromium.launch({ channel: 'chrome', headless: true });
    const page = await browser.newPage({ locale: 'en-US' });
    const base = process.env.IR_BROWSER_BASE, id = process.env.IR_BROWSER_ID;
    stage = 'login';
    await page.goto(base + '/login');
    await page.getByLabel(/Account name|계정 이름/).fill('owner');
    await page.getByLabel(/Password|비밀번호/).fill(process.env.IR_BROWSER_PASSWORD);
    await page.getByRole('button', { name: /Sign in|로그인/ }).click();
    await page.waitForURL(base + '/', { timeout: 20000 });
    if (!id) {
      stage = 'source selection';
      await page.goto(base + '/new');
      await page.locator('main button').filter({ hasText: /SOOP Live/i }).click();
      stage = 'Grid selection';
      const transport = page.getByRole('combobox', { name: /Transport/i });
      await transport.selectOption({ label: 'SOOP Grid (MPEG-TS)' });
      await page.getByLabel(/^Channel\b/).fill(process.env.IR_SOOP_PUBLIC_CHANNEL);
      await page.getByRole('button', { name: /^(Next|다음)$/ }).click();
      stage = 'recording creation';
      const [response] = await Promise.all([
        page.waitForResponse(r => r.url() === base + '/api/recordings' && r.request().method() === 'POST'),
        page.getByRole('button', { name: /^(Start recording|녹화 시작)$/ }).click(),
      ]);
      const sent = response.request().postDataJSON();
      const rec = await response.json();
      if (response.status() !== 201 || !rec.id || sent.adapter_id !== 'soop' ||
          sent.input?.transport !== 'grid' || sent.title) throw Error();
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
