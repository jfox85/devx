// Optional review images are independent of Playwright's failure traces.
export async function captureEvidence(target, options) {
  if (process.env.DEVX_CAPTURE_EVIDENCE === '1') await target.screenshot(options)
}
