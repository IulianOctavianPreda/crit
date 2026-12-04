import { expect, test, type Page } from '@playwright/test';
import { clearAllComments, fileHeader, loadPage, openLineComment, revealFile } from './helpers';
import { ensureRangeFocus, rangeFixture } from './range-helpers';

const picker = (page: Page) => page.locator('#commitDropdownBtn');
const option = (page: Page, sha: string) => page.locator(`.commit-picker-item[data-commit="${sha}"]`);

async function pick(page: Page, sha: string) {
  await picker(page).click();
  await option(page, sha).click();
  await expect(picker(page)).toContainText(sha ? 'only' : 'Full diff');
  await expect(page.locator('#filesContainer .loading')).toHaveCount(0);
}

test.beforeEach(async ({ request }) => {
  await clearAllComments(request);
  const fixture = rangeFixture();
  await expect(await request.post('/api/focus', {
    data: {
      kind: 'range', base_sha: fixture.defaultSHA, head_sha: fixture.headAfter,
      change_number: 123, diff_scope: 'layer',
    },
  })).toBeOK();
});

test.afterEach(async ({ request }) => {
  await ensureRangeFocus(request);
});

test('filters the current review, preserves threads and restores full diff coordinates', async ({ page, request }) => {
  const { base, head, headAfter } = rangeFixture();
  await loadPage(page);
  await expect(picker(page)).toContainText('Full diff');
  await expect(page.locator('.tree-file[data-tree-path="renamed-a.txt"]')).toBeVisible();

  await pick(page, head);
  await expect(page.locator('.tree-file[data-tree-path="a.txt"]')).toHaveCount(0);
  const flow = await revealFile(page, 'flow.mmd');
  const form = await openLineComment(page, flow, 1);
  await form.locator('textarea').fill('Keep the flowchart declaration');
  const posted = page.waitForResponse(r => r.request().method() === 'POST' && r.url().includes('/api/file/comments'));
  await form.locator('.btn-primary').click();
  const response = await posted;
  expect(response.status()).toBe(201);
  const comment = await response.json();
  expect(comment.start_line).toBe(1);
  await expect(page.getByText('Keep the flowchart declaration', { exact: true })).toBeVisible();
  await expect(page.locator(`#filesContainer .comment-card[data-comment-id="${comment.id}"]`)).toHaveCount(1);

  await expect(await request.post(`/api/comment/${comment.id}/replies?path=flow.mmd`, {
    data: { body: 'The declaration survives the next commit' },
  })).toBeOK();

  const historical = await request.post(`/api/file/comments?path=b.txt&commit=${head}`, {
    data: { start_line: 1, end_line: 1, body: 'Comment on the original beta line' },
  });
  await expect(historical).toBeOK();
  const historicalID = (await historical.json()).id;
  const removedStep = await request.post(`/api/file/comments?path=flow.mmd&commit=${head}`, {
    data: { start_line: 2, end_line: 2, body: 'Comment on the replaced step' },
  });
  await expect(removedStep).toBeOK();
  const removedStepID = (await removedStep.json()).id;

  await pick(page, '');
  await expect(page.locator('.tree-file[data-tree-path="renamed-a.txt"]')).toBeVisible();
  const full = await request.get('/api/file/comments?path=flow.mmd');
  await expect(full).toBeOK();
  expect(await full.json()).toMatchObject([{
    id: comment.id, start_line: 2, end_line: 2, replies: [{ body: 'The declaration survives the next commit' }],
  }, { id: removedStepID, start_line: 0, drifted: true }]);
  const original = await request.get('/api/file/comments?path=b.txt');
  expect(await original.json()).toMatchObject([{ id: historicalID, start_line: 0, drifted: true }]);
  await revealFile(page, 'flow.mmd');
  await fileHeader(page, 'flow.mmd').getByRole('button', { name: 'Diagram' }).click();
  const outdated = page.locator(`#filesContainer .outdated-comment .comment-card[data-comment-id="${removedStepID}"]`);
  await expect(outdated).toContainText('Comment on the replaced step');

  await pick(page, headAfter);
  const later = await request.get(`/api/file/comments?path=flow.mmd&commit=${headAfter}`);
  expect(await later.json()).toMatchObject([{ id: comment.id, start_line: 2 }, { id: removedStepID, start_line: 0 }]);
  await pick(page, head);
  const earlier = await request.get(`/api/file/comments?path=flow.mmd&commit=${head}`);
  expect(await earlier.json()).toMatchObject([{ id: comment.id, start_line: 1 }, { id: removedStepID, start_line: 2 }]);

  await pick(page, base);
  const renamed = await request.post(`/api/file/comments?path=a.txt&commit=${base}`, {
    data: { start_line: 1, end_line: 1, body: 'Keep this thread after the rename' },
  });
  await expect(renamed).toBeOK();
  const renamedID = (await renamed.json()).id;
  await expect(await request.post(`/api/comment/${renamedID}/replies?path=a.txt`, {
    data: { body: 'The file moved to renamed-a.txt' },
  })).toBeOK();

  await pick(page, '');
  await expect(page.locator('.tree-file[data-tree-path="a.txt"]')).toHaveCount(0);
  const renamedFile = await revealFile(page, 'renamed-a.txt');
  await expect(renamedFile.locator(`.comment-card[data-comment-id="${renamedID}"]`)).toHaveCount(1);
  const newPath = await request.get('/api/file/comments?path=renamed-a.txt');
  expect(await newPath.json()).toMatchObject([{
    id: renamedID, start_line: 1, replies: [{ body: 'The file moved to renamed-a.txt' }],
  }]);

  await pick(page, base);
  const oldPath = await request.get(`/api/file/comments?path=a.txt&commit=${base}`);
  expect(await oldPath.json()).toMatchObject([{ id: renamedID, start_line: 1 }]);
});

test('keeps the commit picker reachable on a phone with a short file list', async ({ page }) => {
  const { base } = rangeFixture();
  await page.setViewportSize({ width: 390, height: 844 });
  await loadPage(page);
  await expect(page.locator('#mobileFilePickerBar #commitDropdownBtn')).toBeVisible();
  await picker(page).click();
  const menu = page.locator('#commitDropdownMenu');
  await expect(menu).toBeVisible();
  const box = await menu.boundingBox();
  expect(box).not.toBeNull();
  expect(box!.x).toBeGreaterThanOrEqual(0);
  expect(box!.x + box!.width).toBeLessThanOrEqual(390);
  await option(page, base).click();
  await expect(picker(page)).toContainText('only');
  await expect(page.locator('#mobileFilePickerBar #commitDropdownBtn')).toBeVisible();
  await pick(page, '');
});
