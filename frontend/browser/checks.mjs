import assert from 'node:assert/strict';

async function visibleWithinViewport(page, locator) {
  await locator.waitFor({ state: 'visible' });
  const bounds = await locator.boundingBox();
  const viewport = page.viewportSize();
  assert.ok(bounds && bounds.width > 0 && bounds.height > 0, 'control has visible bounds');
  assert.ok(bounds.x >= -1 && bounds.y >= -1 && bounds.x + bounds.width <= viewport.width + 1
    && bounds.y + bounds.height <= viewport.height + 1, `control must stay inside viewport: ${JSON.stringify(bounds)}`);
}

async function activePanel(page, step) {
  const panel = page.locator(`[data-setup-panel="${step}"]:visible`);
  await panel.waitFor({ state: 'visible' });
  return panel;
}

async function next(page, step) {
  const button = page.getByRole('button', { name: '下一步', exact: true });
  await visibleWithinViewport(page, button);
  await button.click();
  return activePanel(page, step);
}

async function wizard(page, baseURL, provider, screenshot) {
  await page.goto(`${baseURL}/browser/?provider=${provider}&save=retry`);
  const open = page.getByRole('button', { name: `打开${provider}渠道向导` });
  await open.click();
  await activePanel(page, 0);
  const channel = page.getByPlaceholder(provider === 'claude' ? '例如：official / backup / openai' : '例如：主渠道');
  await page.getByRole('button', { name: '下一步', exact: true }).click();
  assert.equal(await channel.getAttribute('aria-invalid'), 'true', 'empty channel must be rejected');
  assert.equal(await page.locator('[data-setup-panel="0"]:visible').count(), 1);
  await channel.fill(`${provider}-browser-regression`);

  let panel = await next(page, 1);
  await panel.getByPlaceholder('例如：主账号 / 高倍率组').fill('分组草稿');
  await panel.getByPlaceholder('sk-...', { exact: true }).fill('sk-browser-fixture-only');
  panel = await next(page, 2);
  await panel.getByRole('button', { name: '编辑', exact: true }).first().click();
  const multiplier = page.getByRole('dialog', { name: '普通成本倍率', exact: true });
  await multiplier.waitFor({ state: 'visible' });
  await visibleWithinViewport(page, multiplier.getByRole('button', { name: '保存设置' }));
  await multiplier.getByLabel('总倍率', { exact: true }).fill('40/30');
  await multiplier.getByRole('button', { name: '保存设置' }).click();
  await multiplier.waitFor({ state: 'hidden' });

  await page.getByRole('button', { name: /^返回凭证分组/ }).click();
  panel = await activePanel(page, 1);
  assert.equal(await panel.getByPlaceholder('sk-...', { exact: true }).inputValue(), 'sk-browser-fixture-only');
  assert.equal(await panel.getByPlaceholder('例如：主账号 / 高倍率组').inputValue(), '分组草稿');
  await page.getByRole('button', { name: /^前往成本倍率/ }).click();
  panel = await activePanel(page, 2);
  await panel.getByRole('button', { name: '编辑', exact: true }).first().click();
  await multiplier.waitFor({ state: 'visible' });
  assert.equal(await multiplier.getByLabel('总倍率', { exact: true }).inputValue(), '40/30', 'fractional draft survives step navigation');
  await multiplier.getByRole('button', { name: '取消', exact: true }).click();
  await multiplier.waitFor({ state: 'hidden' });
  panel = await next(page, 3);
  await panel.getByPlaceholder('e.g. api-primary').fill('browser-primary');
  const url = `https://example.invalid/${'long-path-'.repeat(16)}`;
  await panel.getByPlaceholder('https://api.example.com', { exact: true }).fill(url);
  await next(page, 4);
  const dialog = page.getByRole('dialog').first();
  await visibleWithinViewport(page, dialog);
  const complete = page.getByRole('button', { name: '创建渠道', exact: true });
  await visibleWithinViewport(page, complete);
  assert.equal(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth + 1), true, 'long URL must not overflow dialog');
  if (screenshot) await screenshot(page, `${provider}-review-${page.viewportSize().width}`);

  // The first persistence attempt fails, keeping the actual wizard mounted.
  await complete.click();
  await page.getByRole('alert').getByText('回归用例模拟保存失败，请重试').waitFor();
  await complete.click();
  await dialog.waitFor({ state: 'hidden' });
  const result = JSON.parse(await page.getByLabel('保存结果').textContent());
  assert.equal(result.attempts, 2);
  assert.equal(result.saved.channel.name, `${provider}-browser-regression`);
  assert.equal(result.saved.group.name, '分组草稿');
  assert.equal(result.saved.group[provider === 'claude' ? 'token' : 'apiKey'], 'sk-browser-fixture-only');
  assert.equal(result.saved.group.costMultiplier, provider === 'claude' ? '40/30' : 40 / 30, 'submission uses the provider form contract');
  assert.equal(result.saved.endpoint.name, 'browser-primary');
  assert.equal(result.saved.endpoint.baseURL ?? result.saved.endpoint.url, url);
  assert.equal(await open.evaluate(element => element === document.activeElement), true, 'closing wizard restores launcher focus');

  await open.click();
  await page.waitForFunction(() => Boolean(document.activeElement?.closest('[role="dialog"]')));
  await page.keyboard.press('Escape');
  await page.getByRole('dialog').waitFor({ state: 'hidden' });
  assert.equal(await open.evaluate(element => element === document.activeElement), true, 'Escape restores launcher focus');
  return { provider, viewport: page.viewportSize(), attempts: result.attempts };
}

async function credentialStrip(page, baseURL, screenshot) {
  const width = page.viewportSize().width < 1000 ? 320 : 520;
  await page.goto(`${baseURL}/browser/?case=strip&width=${width}`);
  const result = async () => JSON.parse(await page.getByLabel('分组交互结果').textContent());
  const group = page.getByRole('button', { name: /^第二分组-完整长名称-不能被裁掉，/ });
  await group.click();
  assert.equal((await result()).selected, 2);
  assert.equal(await group.getAttribute('aria-pressed'), 'true');
  assert.deepEqual((await result()).opened, [], 'single click only selects');
  await group.dblclick();
  assert.deepEqual((await result()).opened, [2]);
  const edit = page.getByRole('button', { name: '编辑 第二分组-完整长名称-不能被裁掉', exact: true });
  const remove = page.getByRole('button', { name: '删除 第二分组-完整长名称-不能被裁掉', exact: true });
  const add = page.getByRole('button', { name: '添加分组', exact: true });
  for (const button of [edit, remove, add]) await visibleWithinViewport(page, button);
  const boxes = await Promise.all([edit, remove, add].map(button => button.boundingBox()));
  assert.ok(boxes[0].x + boxes[0].width <= boxes[1].x + 1 && boxes[1].x + boxes[1].width <= boxes[2].x + 1, 'actions must not overlap');
  const area = page.getByRole('group', { name: '凭证分组', exact: true });
  assert.equal(Math.round((await area.boundingBox()).height), 32);
  if (width === 320) {
    assert.equal(await area.evaluate(element => element.scrollWidth > element.clientWidth
      && getComputedStyle(element).overflowX === 'auto'), true, 'narrow cards scroll groups horizontally');
  }
  assert.equal(await group.locator('span').filter({ hasText: '第二分组-完整长名称-不能被裁掉' }).evaluate(element => element.scrollWidth <= element.clientWidth + 1), true);
  await edit.click();
  await remove.click();
  await add.click();
  assert.deepEqual((await result()).actions, ['edit', 'delete', 'add']);
  assert.deepEqual((await result()).opened, [2], 'action clicks must not open group details');
  if (screenshot) await screenshot(page, `credential-strip-${page.viewportSize().width}`);
  return { component: 'CredentialGroupStrip', viewport: page.viewportSize(), cardWidth: width };
}

export async function runBrowserChecks(browser, { baseURL, screenshot } = {}) {
  const results = [];
  for (const viewport of [{ width: 1280, height: 800 }, { width: 800, height: 600 }]) {
    const context = await browser.newContext({ viewport, reducedMotion: 'reduce' });
    const page = await context.newPage();
    page.setDefaultTimeout(10000);
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));
    try {
      for (const provider of ['claude', 'codex']) results.push(await wizard(page, baseURL, provider, screenshot));
      results.push(await credentialStrip(page, baseURL, screenshot));
      assert.deepEqual(errors, [], 'browser must not have uncaught errors');
    } catch (error) {
      if (screenshot) await screenshot(page, `failure-${viewport.width}`);
      throw error;
    } finally {
      await context.close();
    }
  }
  return results;
}
