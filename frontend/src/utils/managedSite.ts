export const managedSiteSession = typeof document !== 'undefined' && document.querySelector('meta[name="nightingale-managed-session"]') !== null;
export const managedSiteSessionEnded = '/site/v17/session-ended';

// The Web gateway publishes these page names. Local bookmarks and the
// permission keys stay unchanged when using the native LAN application.
export const executionListPath = managedSiteSession ? '/event-pipeline-executions' : '/event-pipelines-executions';
export const embeddedDetailPath = managedSiteSession ? '/embedded-products' : '/embedded-product';
