/**
 * Background service worker — handles Eagle API calls on behalf of content scripts.
 * Background scripts are not subject to mixed-content restrictions, so they can
 * reach http://localhost:41595 even when the content script runs on https://x.com.
 */

const EAGLE_API_URL = 'http://localhost:41595/api/item/addFromURLs?token=YOUR_EAGLE_API_TOKEN';

chrome.runtime.onMessage.addListener((message, _sender, sendResponse) => {
  if (message.type !== 'saveToEagle') return false;

  fetch(EAGLE_API_URL, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items: message.items }),
  })
    .then(r => r.json())
    .then(data => sendResponse({ ok: true, data }))
    .catch(err => sendResponse({ ok: false, error: err.message }));

  return true; // keep the message channel open for the async response
});
