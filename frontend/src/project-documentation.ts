declare const __OVS_WEBUI_SPA_SOURCE_REVISION__: string | null;

export const projectURL = 'https://github.com/sampsonlor/ovs-webui';
export const frontendSourceRevision = __OVS_WEBUI_SPA_SOURCE_REVISION__;
export const projectSourceURL = projectURL + '/blob/' + (frontendSourceRevision ?? 'main') + '/';
export const implementationDocsURL = projectSourceURL + 'docs/implementation/';
