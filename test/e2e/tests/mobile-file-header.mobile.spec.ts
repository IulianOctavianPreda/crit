import { test, expect, type Locator } from '@playwright/test';
import { mkdtempSync, rmdirSync, unlinkSync, writeFileSync } from 'node:fs';
import { basename, join } from 'node:path';
import { clearAllComments, fileHeader, goSection, loadPage, readFixtureState, revealFile, roundComplete, tapCenter } from './helpers';

test.use({ isMobile: true });

async function expectNoPageOverflow(section: Locator) {
  await expect.poll(() => section.evaluate(item => {
    const pane = document.getElementById('filesContainer')!;
    return Math.max(...[item, pane, document.documentElement].map(el => el.scrollWidth - el.clientWidth));
  })).toBeLessThanOrEqual(1);
}

test.describe('Mobile diff and file-header layout', () => {
  test.beforeEach(async ({ page, request }) => {
    await clearAllComments(request);
    await loadPage(page);
  });

  test('tapping Viewed marks and collapses the file, with the comment action still available', async ({ page }) => {
    const section = await goSection(page);
    const header = section.locator('.pierre-file-header');
    const viewed = header.locator('.file-header-viewed');
    const checkbox = viewed.getByRole('checkbox', { name: 'Viewed' });
    const comment = header.getByRole('button', { name: 'Add file-level comment' });
    await expect(checkbox).not.toBeChecked();
    await expect.poll(async () => {
      const [label, action, title] = await Promise.all([
        viewed.boundingBox(), comment.boundingBox(), header.locator('.filename').boundingBox(),
      ]);
      return !!label && !!action && !!title && label.width >= 44 && label.height >= 44 &&
        label.y > action.y && title.width > 0;
    }).toBe(true);

    await tapCenter(page, viewed);
    await expect(checkbox).toBeChecked();
    await expect(header.locator('.file-header-chevron')).toHaveAttribute('aria-expanded', 'false');
    await expect(section.locator('code[data-unified] [data-line]')).toHaveCount(0);
    await checkbox.press('Space');
    await expect(checkbox).not.toBeChecked();
    await expect(checkbox).toBeFocused();
    await expect(header.locator('.file-header-chevron')).toHaveAttribute('aria-expanded', 'false');

    await header.locator('.file-header-chevron').click();
    await tapCenter(page, comment);
    await expect(section.locator('.comment-form textarea')).toBeVisible();
  });
});

test.describe('Long file paths and code lines', () => {
  let dir: string;
  let fullPath: string;
  let longPath: string;

  test.beforeAll(async ({ request }) => {
    const fixture = readFixtureState().CRIT_FIXTURE_DIR;
    dir = mkdtempSync(join(fixture, 'zz-mobile-fixtures-reviewing-changes-on-a-narrow-screen-'));
    const filename = 'verify-horizontal-scrolling-for-a-long-file-path.md';
    fullPath = join(dir, filename);
    longPath = basename(dir) + '/' + filename;
    writeFileSync(fullPath, '```text\nLong code line: https://example.test/reviews/' + 'abcdefghijklmnopqrstuvwxyz'.repeat(5) + '/end\n```\n');
    await roundComplete(request);
  });

  test.afterAll(async ({ request }) => {
    if (fullPath) unlinkSync(fullPath);
    if (dir) rmdirSync(dir);
    await roundComplete(request);
  });

  test.beforeEach(async ({ page, request }) => {
    await clearAllComments(request);
    await loadPage(page);
  });

  test('long paths default to ellipsis and can scroll without moving the Copy button', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    const picker = page.locator('#mobileFilePicker');
    await picker.selectOption(longPath);
    const header = fileHeader(page, longPath);
    await expect(header).toBeInViewport();
    const section = await revealFile(page, longPath);
    const path = header.locator('.file-header-path');
    const filename = path.locator('.filename');
    await expect(path).toHaveText(longPath);
    await expect(filename).toHaveCSS('text-overflow', 'ellipsis');
    await expect.poll(() => filename.evaluate(el => el.scrollWidth - el.clientWidth)).toBeGreaterThan(0);
    await expect(path).not.toHaveAttribute('tabindex');
    await expectNoPageOverflow(section);

    await page.getByRole('button', { name: 'Settings', exact: true }).click();
    const setting = page.getByRole('combobox', { name: 'Mobile file paths' });
    await expect(setting).toHaveValue('ellipsis');
    await setting.selectOption('scroll');
    await page.getByRole('dialog', { name: 'Settings' }).getByRole('button', { name: 'Close' }).tap();
    await expect(path).toHaveCSS('overflow-x', 'auto');
    await expect(path).toHaveAttribute('tabindex', '0');
    const copy = header.getByRole('button', { name: 'Copy file path' });
    const before = await copy.boundingBox();
    await path.press('ArrowRight');
    await expect.poll(() => path.evaluate(el => el.scrollLeft)).toBeGreaterThan(0);
    expect((await copy.boundingBox())?.x).toBe(before?.x);
    await expectNoPageOverflow(section);
    await path.click();
    await expect(header.locator('.file-header-chevron')).toHaveAttribute('aria-expanded', 'true');
    await copy.click();
    expect((await page.evaluate(() => navigator.clipboard.readText())).endsWith(longPath)).toBe(true);

    await loadPage(page);
    await revealFile(page, longPath);
    await expect(path).toHaveCSS('overflow-x', 'auto');
    await page.setViewportSize({ width: 1024, height: 812 });
    await revealFile(page, longPath);
    await expect(path).toHaveCSS('overflow-x', 'hidden');
    await expect(path).not.toHaveAttribute('tabindex');
  });

  test('unified diff and rendered Markdown both honor Long code lines', async ({ page }) => {
    const section = await revealFile(page, longPath);
    const header = fileHeader(page, longPath);
    const diff = section.locator('pre[data-overflow]');
    const line = section.locator('code[data-unified] [data-line]').filter({ hasText: 'Long code line:' });
    const code = section.locator('.document-wrapper .line-content.code-line').filter({ hasText: 'Long code line:' });
    const settings = page.getByRole('button', { name: 'Settings', exact: true });
    const overflow = page.getByRole('combobox', { name: 'Long code lines' });

    await expect(line).toBeVisible();
    await expect(section.locator('code[data-additions], code[data-deletions]')).toHaveCount(0);
    await expect(diff).toHaveAttribute('data-overflow', 'scroll');
    await expectNoPageOverflow(section);

    await header.getByRole('button', { name: 'Document', exact: true }).click();
    await expect(code).toHaveCSS('white-space', 'pre');
    await expect.poll(() => code.evaluate(el => el.scrollWidth - el.clientWidth)).toBeGreaterThan(0);
    await expectNoPageOverflow(section);

    await settings.click();
    await overflow.selectOption('wrap');
    await page.getByRole('dialog', { name: 'Settings' }).getByRole('button', { name: 'Close' }).tap();
    await expect(code).toHaveCSS('white-space', 'pre-wrap');
    await expect.poll(() => code.evaluate(el => el.scrollWidth - el.clientWidth)).toBe(0);
    await expectNoPageOverflow(section);

    await header.getByRole('button', { name: 'Diff', exact: true }).click();
    await expect(diff).toHaveAttribute('data-overflow', 'wrap');
    await expect(line).toBeVisible();
    await expectNoPageOverflow(section);
  });
});
