import { expect, type Locator } from '@playwright/test';

export async function expectObservationTime(time: Locator, locale: 'en-US' | 'zh-CN', timestamp?: string) {
  await expect(time).toHaveAttribute('datetime', timestamp ?? /^\d{4}-\d{2}-\d{2}T/);
  const display = await time.evaluate((element, language) => new Intl.DateTimeFormat(language, {
    year: 'numeric', month: 'short', day: 'numeric',
    hour: 'numeric', minute: '2-digit', second: '2-digit', timeZoneName: 'short',
  }).format(new Date(element.getAttribute('datetime') ?? '')), locale);
  await expect(time).toHaveText(display);
}
