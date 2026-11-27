/**
 * Background service worker — handles Eagle API calls on behalf of content scripts.
 * Background scripts are not subject to mixed-content restrictions, so they can
 * reach http://localhost:41595 even when the content script runs on https://x.com.
 */

// Eagle Web API v2 item/add: each item is {url, name, website, tags, annotation};
// Eagle downloads the URL itself (replaces v1 item/addFromURLs). Eagle accepts
// requests from this machine without an API token, so none is stored here.
const EAGLE_API_URL = 'http://localhost:41595/api/v2/item/add';

chrome.runtime.onMessage.addListener((message, _sender, sendResponse) => {
  if (message.type !== 'saveToEagle') return false;

  fetch(EAGLE_API_URL, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items: message.items }),
  })
    .then(r => r.json().catch(() => ({ message: `HTTP ${r.status}` })))
    .then(data => {
      if (data && data.status === 'success') {
        sendResponse({ ok: true, data });
      } else {
        sendResponse({ ok: false, error: (data && data.message) || 'Eagle rejected the request' });
      }
    })
    .catch(err => sendResponse({ ok: false, error: err.message }));

  return true; // keep the message channel open for the async response
});
