import { api, ApiError } from '@/api/http';
import { tr } from '@/i18n';
import type { ReleaseRun } from '@/types';
import { rememberReleaseSession } from '@/utils/releaseSession';
import type { ReleaseContext } from './context';
// All values belong to this dialog's view model; external data enters through api.
export function installProgress(ctx: ReleaseContext) {
    let viewEpoch = 0;
    let currentRequest: AbortController | undefined;
    ctx.stopPoll = () => {
        viewEpoch++;
        if (ctx.pollTimer) clearTimeout(ctx.pollTimer);
        ctx.pollTimer = null;
        currentRequest?.abort();
        currentRequest = undefined;
    };

    function resetView(run: ReleaseRun | null) {
        ctx.stopPoll();
        ctx.confirmAction.value = null;
        ctx.activeRun.value = run;
        ctx.logs.value = [];
        ctx.runTargets.value = [];
        ctx.runArtifacts.value = [];
        ctx.runAutomation.value = null;
        ctx.runDeliveries.value = [];
        ctx.cloudBuild.value = null;
        ctx.retryMetadataLoaded.value = false;
        ctx.retryConfirmationRequired.value = undefined;
        ctx.retryConfirmationTargets.value = [];
        ctx.runConnectionError.value = '';
    }
    ctx.showRun = function (run: ReleaseRun) {
        if (ctx.disposed) return;
        resetView(run);
        ctx.error.value = '';
        ctx.submissionUncertain.value = false;
        rememberReleaseSession({ appId: ctx.props.app.id, runId: run.id });
        ctx.schedulePoll(0);
    };
    ctx.historyStatus = function (run: ReleaseRun) {
        if (run.status === 'succeeded')
            return run.pushRemote ? tr("查看发布结果") : tr("本地完成");
        if (/cancelled/.test(run.errorCode || '')) return tr('已取消');
        return run.status === 'failed' ? tr("失败") : tr("进行中");
    };
    ctx.schedulePoll = function (delay = 700) {
        if (ctx.disposed)
            return;
        if (ctx.pollTimer)
            clearTimeout(ctx.pollTimer);
        ctx.pollTimer = setTimeout(() => void ctx.poll(), delay);
    };
    ctx.poll = async function () {
        const run = ctx.activeRun.value;
        if (!run || ctx.disposed || ctx.retrying.value) return;
        ctx.stopPoll();
        const controller = currentRequest = new AbortController();
        const current = () => !controller.signal.aborted && !ctx.disposed && ctx.activeRun.value?.id === run.id;
        try {
            const lastId = ctx.logs.value[ctx.logs.value.length - 1]?.id || 0;
            const view = await api.getReleaseRun(run.id, lastId, controller.signal);
            if (!current()) return;
            if (view.run.id !== run.id || view.run.appId !== ctx.props.app.id)
                throw new Error(tr('构建任务与当前项目不匹配，请重新读取。'));
            ctx.activeRun.value = { ...view.run, canRetry: view.canRetry };
            if (view.retryBlocked) ctx.error.value = view.retryBlocked;
            ctx.runConnectionError.value = '';
            ctx.runTargets.value = view.targets || [];
            ctx.runArtifacts.value = view.artifacts || [];
            ctx.runAutomation.value = view.automation || null;
            ctx.runDeliveries.value = view.deliveries || [];
            ctx.cloudBuild.value = view.cloudBuild || null;
            ctx.retryConfirmationRequired.value = view.retryConfirmationRequired;
            ctx.retryConfirmationTargets.value = view.retryConfirmationTargets || [];
            ctx.retryMetadataLoaded.value = true;
            const page = view.logs || [];
            ctx.logs.value.push(...page);
            // A terminal run can still have unread pages, including the failure.
            if (view.hasMoreLogs ?? page.length === 500) return ctx.schedulePoll(0);
            if (view.run.status === 'queued' || view.run.status === 'running') return ctx.schedulePoll();

            const history = await api.listReleases(ctx.props.app.id, 10, controller.signal).catch(() => null);
            if (!current()) return;
            if (history) ctx.history.value = history;
            // ReleaseDeliveryStatus checks pending deployments and emits refresh.
            const waitingForCloud = ctx.automationHandedOff.value && !ctx.cloudBuildSettled.value;
            if (view.run.status === 'succeeded' && (waitingForCloud || ctx.runDeliveries.value.some(item => item.syncState === 'unverified')))
                ctx.schedulePoll(15000);
        }
        catch (reason) {
            if (!current()) return;
            ctx.runConnectionError.value = ctx.messageOf(reason);
            ctx.schedulePoll(1500);
        }
    };
    ctx.retry = async function (externalActionsConfirmed = false) {
        if (ctx.disposed || !ctx.activeRun.value || !ctx.retryable.value || ctx.retrying.value || !ctx.retryMetadataLoaded.value || ctx.runConnectionError.value)
            return;
        if (ctx.customRetryConfirmation.value && !externalActionsConfirmed) {
            ctx.confirmAction.value = 'retry';
            return;
        }
        ctx.stopPoll();
        const epoch = viewEpoch;
        const runId = ctx.activeRun.value.id;
        const current = () => !ctx.disposed && epoch === viewEpoch && ctx.activeRun.value?.id === runId;
        ctx.retrying.value = true;
        ctx.error.value = '';
        try {
            // Clicking retry authorizes resuming this same upload. Older sidecars also
            // require the flag for Git uploads; custom commands retain explicit consent.
            const legacyUpload = ctx.retryConfirmationRequired.value === undefined && !ctx.customRetryConfirmation.value && ctx.retryUpload.value;
            const run = await api.retryRelease(runId, externalActionsConfirmed || legacyUpload);
            if (current()) {
                ctx.activeRun.value = run;
                ctx.schedulePoll(0);
            }
        }
        catch (reason) {
            if (current()) {
                ctx.error.value = ctx.releaseErrorMessage(reason);
                if (reason instanceof ApiError && reason.code === 'external_actions_confirmation_required') {
                    ctx.retryConfirmationRequired.value = true;
                }
                // A lost response may still refer to a queued retry; read, never resubmit.
                ctx.retryMetadataLoaded.value = false;
                ctx.schedulePoll(0);
            }
        }
        finally {
            ctx.retrying.value = false;
        }
    };
    ctx.confirmSensitiveAction = async function () {
        const action = ctx.confirmAction.value;
        ctx.confirmAction.value = null;
        if (action === 'retry')
            await ctx.retry(true);
        else if (action === 'regenerate-notes')
            await ctx.generateReleaseNotesDraft(true, true);
    };
    // Leaving a historical record only clears its viewer, never the release draft.
    ctx.leaveRunView = function () {
        if (!ctx.activeRun.value || !['queued', 'running'].includes(ctx.activeRun.value.status))
            rememberReleaseSession({ appId: ctx.props.app.id });
        resetView(null);
    };
    ctx.startNew = function () {
        ctx.preparation.value = null;
        const run = ctx.activeRun.value;
        if (run?.status === 'failed' && !run.commitSha
            && ['preparing', 'delivery_connecting', 'delivery_preflight'].includes(run.stage)
            && ctx.candidateReady.value) {
            // A connection failure did not consume the accepted candidate. Keep
            // the draft, exceptions and completed checks; publish validates the
            // repository fingerprint again before any changes.
            ctx.leaveRunView();
            ctx.error.value = '';
            return;
        }
        ctx.candidate.value = null;
        ctx.candidateSignature.value = '';
        ctx.leaveRunView();
        ctx.cancelReleaseNotesDraft();
        ctx.releaseNotes.value = '';
        ctx.releaseNotesDirty.value = false;
        ctx.releaseNotesStale.value = false;
        ctx.releaseNotesGeneratedFor.value = '';
        ctx.releaseNotesError.value = '';
        ctx.commitMessageDirty.value = false;
        void ctx.load();
    };
}
