import { api, ApiError } from '@/api/http';
import { tr } from '@/i18n';
import type { ReleaseCandidate, ReleaseCandidateRequest, ReleaseCheckProfile, ReleaseFileClassification, ReleaseFileRule } from '@/types';
import { hasReleaseIssues } from '@/utils/releaseIssues';
import { recommendedReleaseSelection } from '@/utils/releaseSafety';
import { computed, nextTick } from 'vue';
import type { ExecutionPhase, ReleaseContext } from './context';
// All values belong to this dialog's view model; external data enters through api.
export function installCandidate(ctx: ReleaseContext) {
    ctx.phaseOptions = computed<Array<{
        key: ExecutionPhase;
        label: string;
        hint: string;
        risky: boolean;
    }>>(() => ([
        { key: 'build', label: tr("构建"), hint: tr("生成可运行代码"), risky: false },
        { key: 'package', label: tr("打包"), hint: tr("生成安装包或压缩包"), risky: false },
        { key: 'publish', label: tr("上传"), hint: tr("上传到发布平台"), risky: true },
        { key: 'deploy', label: tr("部署上线"), hint: tr("让线上用户看到新版"), risky: true },
    ]));
    ctx.safetyFiles = computed(() => {
        const files = ctx.candidate.value && !ctx.candidateStale.value ? ctx.candidate.value.classifications : ctx.preflight.value?.classifications || [];
        if (!ctx.outsidePaths.value.size) return files;
        return files.map(file => file.category === 'recommend' && ctx.outsidePaths.value.has(file.path)
            ? { ...file, outsideSelection: true } : file);
    });
    ctx.candidateRequest = computed<ReleaseCandidateRequest>(() => ({
        smartSync: ctx.smartSync.value || undefined,
        skipChecks: !ctx.checksEnabled.value,
        intent: ctx.releaseIntent.value, statusFingerprint: ctx.preflight.value?.statusFingerprint || '', selectedPaths: ctx.selectedPaths.value,
        manualDecisions: ctx.manualDecisions.value, sensitiveExceptions: ctx.sensitiveExceptions.value, targetVersion: ctx.createTag.value ? ctx.primaryTargetVersion.value : '',
        versions: ctx.createTag.value ? ctx.plannedVersions.value.map(version => ({ versionGroupId: version.versionGroupId, targetVersion: version.targetVersion })) : [],
        createTag: ctx.createTag.value, pushRemote: ctx.pushRemote.value, versionMode: ctx.versionMode.value,
        buildMode: ctx.gitOnly.value ? 'none' : ctx.buildMode.value, selectedTargets: ctx.selectedTargets.value,
    }));
    ctx.currentCandidateSignature = computed(() => JSON.stringify(ctx.candidateRequest.value));
    ctx.submissionPlanSignature = computed(() => {
        const { statusFingerprint: _statusFingerprint, ...plan } = ctx.candidateRequest.value;
        return JSON.stringify({ plan, commitMessage: ctx.commitMessage.value, releaseNotes: ctx.createTag.value ? ctx.releaseNotes.value : '' });
    });
    ctx.candidateStale = computed(() => !!ctx.candidate.value && ctx.candidateSignature.value !== ctx.currentCandidateSignature.value);
    ctx.reviewStale = computed(() => !!ctx.candidate.value && (['stale', 'cancelled'].includes(ctx.candidate.value.status) ||
        (ctx.candidateStale.value && ctx.reviewSignature.value !== ctx.currentCandidateSignature.value)));
    ctx.pendingFindings = computed(() => ctx.candidate.value?.sensitiveFindings.filter(finding => !ctx.findingDecisions.value[finding.fingerprint]) || []);
    ctx.candidateReady = computed(() => !ctx.checkingCandidate.value && !ctx.candidateStale.value && !!ctx.candidate.value && (ctx.releaseIntent.value === 'formal' ? ctx.candidate.value.accepted : ctx.candidate.value.canSaveProgress && ctx.candidate.value.status === 'ready'));
    ctx.candidateNeedsAttention = computed(() => ctx.checksEnabled.value && hasReleaseIssues(ctx.candidate.value));
    ctx.showReleaseIssues = async function () {
        await ctx.switchReleaseTab('publish');
        await nextTick();
        const panel = ctx.bodyRef.value?.querySelector<HTMLElement>('.candidate-result');
        panel?.scrollIntoView({ block: 'center' });
        panel?.focus({ preventScroll: true });
    };
    ctx.chooseSafetyFile = function (file: ReleaseFileClassification, included: boolean) {
        if (file.category === 'sensitive' && included)
            return;
        const reviewedFindings = !included && !ctx.reviewStale.value && !ctx.checkingCandidate.value
            ? ctx.candidate.value?.sensitiveFindings.filter(finding => finding.path === file.path) || [] : [];
        ctx.selected.value = { ...ctx.selected.value, [file.path]: included };
        ctx.manualDecisions.value = [...ctx.manualDecisions.value.filter(item => item.path !== file.path), { path: file.path, decision: included ? 'include' : 'exclude', contentFingerprint: file.contentFingerprint }];
        if (reviewedFindings.length) {
            for (const finding of reviewedFindings)
                ctx.findingDecisions.value[finding.fingerprint] = 'exclude';
            ctx.reviewSignature.value = ctx.currentCandidateSignature.value;
            ctx.continueResolvedReview();
        }
    };
    ctx.adoptRecommended = function () { ctx.selected.value = recommendedReleaseSelection(ctx.safetyFiles.value); ctx.manualDecisions.value = []; };
    ctx.recordSensitiveException = function (finding: ReleaseCandidate['sensitiveFindings'][number], reason: string) {
        if (ctx.checkingCandidate.value || ctx.reviewStale.value || !reason.trim() || ctx.findingDecisions.value[finding.fingerprint] ||
            !ctx.candidate.value?.sensitiveFindings.some(item => item.fingerprint === finding.fingerprint && item.contentFingerprint === finding.contentFingerprint))
            return;
        ctx.sensitiveExceptions.value = [...ctx.sensitiveExceptions.value.filter(item => item.findingFingerprint !== finding.fingerprint), { path: finding.path, findingFingerprint: finding.fingerprint, contentFingerprint: finding.contentFingerprint, reason: reason.trim() }];
        ctx.findingDecisions.value[finding.fingerprint] = 'allow';
        ctx.reviewSignature.value = ctx.currentCandidateSignature.value;
        ctx.continueResolvedReview();
    };
    ctx.continueResolvedReview = function () {
        if (ctx.pendingFindings.value.length || ctx.candidate.value?.dependencyFindings.some(item => item.blocked))
            return;
        // Do not publish here. Validate once after the entire batch is resolved.
        ctx.resolvingReview.value = true;
        void ctx.inspectCandidate(true).finally(() => { ctx.resolvingReview.value = false; });
    };
    ctx.changeReleaseIntent = function (intent: 'formal' | 'save-progress') {
        if (ctx.checkingCandidate.value || ctx.publishing.value || ctx.autoSubmitting.value || ctx.releaseIntent.value === intent)
            return;
        const enteringRelease = intent === 'formal' && ctx.releaseIntent.value !== intent;
        ctx.captureTargetPreferences();
        ctx.editedReleaseOptions.add('intent');
        ctx.editedReleaseOptions.add('targets');
        ctx.editedReleaseOptions.add('tag');
        ctx.editedReleaseOptions.add('version');
        ctx.releaseIntent.value = intent;
        ctx.gitOnly.value = intent === 'save-progress';
        if (intent === 'save-progress') {
            ctx.editedReleaseOptions.add('targets');
            ctx.editedReleaseOptions.add('push');
            ctx.editedReleaseOptions.add('tag');
            ctx.editedReleaseOptions.add('version');
            ctx.gitOnly.value = true;
            ctx.createTag.value = false;
            ctx.applySyncPolicy();
            // Keep the release draft for switching back. gitOnly removes these
            // targets from validation and the execution request, not from memory.
        }
        else {
            ctx.createTag.value = true;
        }
        if (enteringRelease) {
            ctx.restoreTargetPreferences();
            ctx.selectSingleBuildPlatform(true);
        }
        ctx.applySyncPolicy();
        ctx.setDefaultCommitMessage();
    };
    ctx.refreshSafety = async function () {
        try {
            ctx.applyPreflight(await api.releasePreflight(ctx.props.app.id, false), false, true);
        }
        catch (reason) {
            ctx.error.value = ctx.messageOf(reason);
        }
    };
    ctx.ignoreSafetyFile = async function (file: ReleaseFileClassification) {
        return ctx.ignoreSafetyFiles([file]);
    };
    ctx.updateManagedIgnores = async function (id: string, enabled: boolean) {
        const policy = ctx.preflight.value?.managedIgnores;
        if (!policy || ctx.ignoringFile.value || ctx.checkingCandidate.value || ctx.publishing.value || ctx.autoSubmitting.value || ctx.pendingIgnoreCount.value)
            throw new Error(tr('当前不能修改忽略清单，请稍后重试。'));
        ctx.ignoringFile.value = true;
        const oldFiles = new Map(ctx.safetyFiles.value.map(file => [file.path, file.contentFingerprint]));
        const oldSelection = { ...ctx.selected.value };
        const oldDecisions = [...ctx.manualDecisions.value];
        try {
            const result = await api.updateReleaseIgnores(ctx.props.app.id, id, enabled, policy.revision);
            if (ctx.disposed) return;
            ctx.candidate.value = null;
            ctx.candidateSignature.value = '';
            ctx.applyPreflight(result.preflight, false, true);
            // Preserve unrelated choices only when their content is unchanged.
            const fresh = new Map(ctx.safetyFiles.value.map(file => [file.path, file.contentFingerprint]));
            for (const [path, fingerprint] of fresh) {
                if (oldFiles.get(path) === fingerprint && path in oldSelection)
                    ctx.selected.value[path] = oldSelection[path];
            }
            ctx.manualDecisions.value = oldDecisions.filter(item => fresh.get(item.path) === item.contentFingerprint);
        } finally {
            ctx.ignoringFile.value = false;
        }
    };
    ctx.ignoreSafetyFiles = async function (files: ReleaseFileClassification[]) {
        if (!files.length || ctx.ignoringFile.value || ctx.checkingCandidate.value || ctx.publishing.value || ctx.autoSubmitting.value || files.some(file => file.tracked))
            throw new Error(tr('当前不能修改忽略清单，请稍后重试。'));
        ctx.ignoringFile.value = true;
        try {
            const result = await api.ignoreReleaseFiles(ctx.props.app.id, files.map(({path,contentFingerprint}) => ({path,contentFingerprint})));
            if (!ctx.disposed) {
                ctx.candidate.value = null;
                ctx.candidateSignature.value = '';
                const ignored = new Set(files.map(file => file.path));
                ctx.manualDecisions.value = ctx.manualDecisions.value.filter(item => !ignored.has(item.path));
                ctx.applyPreflight(result.preflight, false, true);
            }
            return result.ignoreFiles.join('、');
        } finally {
            ctx.ignoringFile.value = false;
        }
    };
    ctx.inspectCandidate = async function (reuseReview = false, approval?: string) {
        if (ctx.checkingCandidate.value || ctx.ignoringFile.value || !ctx.preflight.value)
            return false;
        ctx.checkingCandidate.value = true;
        ctx.error.value = '';
        ctx.errorCode.value = '';
        ctx.mergeReview.value = null;
        ctx.versionPlanNotice.value = '';
        const epoch = ++ctx.candidateEpoch;
        const controller = new AbortController();
        ctx.candidateAbort = controller;
        try {
            // Invalidate a previously accepted repair before any asynchronous work.
            if (reuseReview !== true && ctx.candidate.value?.sync?.resolution) {
                ctx.candidate.value = null;
                ctx.candidateSignature.value = '';
            }
            await ctx.savePreparation('checking');
            if (ctx.disposed || epoch !== ctx.candidateEpoch) return false;
            const previous = ctx.candidateSignature.value ? JSON.parse(ctx.candidateSignature.value) : null;
            const current = JSON.parse(JSON.stringify(ctx.candidateRequest.value)) as ReleaseCandidateRequest;
            const withoutExceptions = (value: ReleaseCandidateRequest) => { const { sensitiveExceptions: _exceptions, ...plan } = value; return JSON.stringify(plan); };
            const reuse = reuseReview === true && ctx.candidate.value && previous && withoutExceptions(previous) === withoutExceptions(current) &&
                !['stale','cancelled','running'].includes(ctx.candidate.value.status);
            let request: ReleaseCandidateRequest;
            let prepared: ReleaseCandidate;
            if (reuse) {
                request = current;
                prepared = await api.reviewReleaseCandidate(ctx.props.app.id, ctx.candidate.value!.id, request.sensitiveExceptions, controller.signal);
            } else {
                if (reuseReview === true && ctx.candidate.value?.sync?.resolution) {
                    ctx.candidate.value = null;
                    ctx.candidateSignature.value = '';
                }
                await api.saveReleaseProfile(ctx.props.app.id, ctx.profileBody());
                if (ctx.disposed || epoch !== ctx.candidateEpoch)
                    return false;
                const fresh = await api.releasePreflight(ctx.props.app.id, false);
                if (ctx.disposed || epoch !== ctx.candidateEpoch)
                    return false;
                ctx.applyPreflight(fresh, false, true);
                request = JSON.parse(JSON.stringify(ctx.candidateRequest.value)) as ReleaseCandidateRequest;
                const previewRequest = approval ? { ...request, mergeApproval: approval } : request;
                prepared = await api.prepareReleaseCandidate(ctx.props.app.id, previewRequest, controller.signal);
                if (ctx.disposed || epoch !== ctx.candidateEpoch) return false;
                if (request.smartSync) {
                    if (!prepared.sync)
                        throw new Error(tr('当前后端不支持隔离发布，请更新后重新预览。'));
                    if (JSON.stringify(request) !== ctx.currentCandidateSignature.value)
                        throw new Error(tr('发布内容已变化，请核对后再次确认。'));
                    for (const version of prepared.sync.versions) {
                        const pf = ctx.preflight.value!;
                        pf.suggestedVersions[version.versionGroupId] = version.suggestedVersion;
                        if (version.prefix) pf.latestGroupTags[version.versionGroupId] = version.latestTag;
                        else {
                            pf.latestTag = version.latestTag;
                            pf.suggestedVersion = version.suggestedVersion;
                        }
                    }
                    request = JSON.parse(ctx.currentCandidateSignature.value) as ReleaseCandidateRequest;
                }
            }
            if (ctx.disposed || epoch !== ctx.candidateEpoch)
                return false;
            ctx.candidate.value = prepared;
            await ctx.savePreparation('checking');
            if (ctx.disposed || epoch !== ctx.candidateEpoch) return false;
            ctx.candidateSignature.value = JSON.stringify(request);
            ctx.reviewSignature.value = '';
            ctx.findingDecisions.value = {};
            if (request.intent === 'save-progress')
                return prepared.canSaveProgress && prepared.status === 'ready';
            if (request.skipChecks)
                return prepared.checksSkipped === true && prepared.accepted && prepared.status === 'skipped';
            if (prepared.sensitiveFindings.length || prepared.dependencyFindings.some(item => item.blocked) ||
                prepared.checkResults.some(check => check.id === 'rundock:scope' && check.status === 'blocked'))
                return false;
            if (prepared.accepted && prepared.status === 'passed') return true;
            ctx.candidate.value = { ...prepared, status: 'running' };
            const poll = async () => {
                try {
                    const view = await api.getReleaseCandidate(ctx.props.app.id, prepared.id);
                    if (ctx.checkingCandidate.value && epoch === ctx.candidateEpoch && !ctx.disposed)
                        ctx.candidate.value = view;
                }
                catch { }
                finally {
                    if (ctx.checkingCandidate.value && epoch === ctx.candidateEpoch && !ctx.disposed)
                        ctx.candidatePoll = setTimeout(poll, 800);
                }
            };
            ctx.candidatePoll = setTimeout(poll, 800);
            const checked = await api.checkReleaseCandidate(ctx.props.app.id, prepared.id);
            if (ctx.disposed || epoch !== ctx.candidateEpoch)
                return false;
            ctx.candidate.value = checked;
            return checked.accepted;
        }
        catch (reason) {
            if (!ctx.disposed && epoch === ctx.candidateEpoch) {
                ctx.error.value = ctx.messageOf(reason);
                ctx.errorCode.value = reason instanceof ApiError ? reason.code : '';
                ctx.mergeReview.value = reason instanceof ApiError ? reason.mergeReview ?? null : null;
                if (ctx.candidate.value)
                    ctx.candidate.value = { ...ctx.candidate.value, status: 'stale', accepted: false, canSaveProgress: false };
            }
            return false;
        }
        finally {
            if (epoch === ctx.candidateEpoch) {
                ctx.candidateAbort = null;
                ctx.checkingCandidate.value = false;
                if (ctx.candidatePoll)
                    clearTimeout(ctx.candidatePoll);
                try { await ctx.savePreparation(ctx.error.value ? 'error' : ctx.candidateReady.value ? 'ready' : ctx.candidate.value?.status === 'cancelled' ? 'cancelled' : 'blocked'); }
                catch(reason) { ctx.error.value = tr('无法保存发布准备记录，请检查本机服务后重试。') + ' ' + ctx.messageOf(reason); }
            }
        }
    };
    ctx.cancelCandidate = async function () {
        const epoch = ++ctx.candidateEpoch;
        ctx.candidateAbort?.abort();
        ctx.candidateAbort = null;
        if (ctx.candidatePoll)
            clearTimeout(ctx.candidatePoll);
        if (ctx.candidate.value) {
            try {
                const view = await api.cancelReleaseCandidate(ctx.props.app.id, ctx.candidate.value.id);
                if (!ctx.disposed && epoch === ctx.candidateEpoch)
                    ctx.candidate.value = view;
            }
            catch (reason) {
                if (!ctx.disposed && epoch === ctx.candidateEpoch)
                    ctx.error.value = ctx.messageOf(reason);
            }
        }
        if (!ctx.disposed && epoch === ctx.candidateEpoch) {
            ctx.checkingCandidate.value = false;
            try { await ctx.savePreparation('cancelled'); } catch { ctx.error.value = tr('检查已停止，但记录保存失败。请恢复连接后重新核对。'); }
        }
    };
    ctx.saveSafetyConfig = async function (rules: ReleaseFileRule[], checks: ReleaseCheckProfile[]) {
        if (!ctx.releaseConfig.value)
            return;
        ctx.configSaving.value = true;
        try {
            const saved = await api.saveReleaseConfig(ctx.props.app.id, { ...ctx.releaseConfig.value, fileRules: rules, checkProfiles: checks });
            ctx.applyReleaseConfig(saved);
            await ctx.refreshSafety();
        }
        catch (reason) {
            ctx.error.value = ctx.messageOf(reason);
        }
        finally {
            ctx.configSaving.value = false;
        }
    };
}
