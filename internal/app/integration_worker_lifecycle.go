package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
)

// Run supervises each installed worker with bounded restart until ctx ends or
// the plugin is deactivated. Deactivation cancels the in-flight worker with a
// typed cause and persists that cancellation in the worker status.
func (m *integrationManager) Run(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if len(m.workers) != 0 {
		return m.runAll(ctx)
	}
	if !m.claimRun() {
		return errIntegrationManagerRunning
	}
	defer m.releaseRun()
	defer m.dropExtensionBindings()
	runnable, _, err := m.workerRunnable(ctx)
	if err != nil {
		return err
	}
	if !runnable {
		return m.reportDeactivation(ctx)
	}

	workerCtx, cancelWorker := context.WithCancelCause(ctx)
	defer cancelWorker(nil)
	done := make(chan error, 1)
	go func() {
		done <- superviseIntegrationWorker(workerCtx, m.runGeneration, m.waitBeforeRestart)
	}()

	ticker := time.NewTicker(pluginActivationPollInterval)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			cancelWorker(context.Cause(ctx))
			retireErr := m.retireGeneration(context.Cause(ctx))
			return errors.Join(retireErr, m.waitForRetirement(done))
		case <-ticker.C:
			runnable, artifactSHA256, err := m.workerRunnable(ctx)
			if err != nil {
				cancelWorker(err)
				retireErr := m.retireGeneration(err)
				return errors.Join(err, retireErr, m.waitForRetirement(done))
			}
			if runnable && m.artifactReplaced(artifactSHA256) {
				cancelWorker(errIntegrationWorkerUpdated)
				retireErr := m.retireGeneration(errIntegrationWorkerUpdated)
				return errors.Join(errIntegrationWorkerUpdated, retireErr, m.waitForRetirement(done))
			}
			if runnable {
				continue
			}
			cancelWorker(integrationhost.ErrPluginDeactivated)
			retireErr := m.retireGeneration(integrationhost.ErrPluginDeactivated)
			stopErr := m.waitForRetirement(done)
			return errors.Join(m.reportDeactivation(ctx), retireErr, stopErr)
		}
	}
}

func (m *integrationManager) claimRun() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return false
	}
	m.running = true
	return true
}

func (m *integrationManager) releaseRun() {
	m.mu.Lock()
	m.running = false
	m.mu.Unlock()
}

// workerRunnable reports whether the worker may run and the artifact digest
// its row records (ApplyUpdate moves it to the verified candidate).
func (m *integrationManager) workerRunnable(ctx context.Context) (bool, string, error) {
	active, err := m.st.PluginActivation(ctx, m.pluginID)
	if err != nil {
		return false, "", fmt.Errorf("integrationhost: read plugin activation: %w", err)
	}
	if !active {
		return false, "", nil
	}
	worker, ok, err := m.st.IntegrationWorker(ctx, m.pluginID)
	if err != nil {
		return false, "", fmt.Errorf("integrationhost: read worker state: %w", err)
	}
	if !ok {
		return false, "", nil
	}
	return worker.State != "disabled" && worker.State != "failed", worker.ArtifactSHA256, nil
}

// artifactReplaced reports whether an applied update recorded a different
// artifact than the one this manager launches.
func (m *integrationManager) artifactReplaced(artifactSHA256 string) bool {
	m.mu.Lock()
	current := m.artifact.VerifiedSHA256
	m.mu.Unlock()
	return artifactSHA256 != "" && current != "" && artifactSHA256 != current
}

// superviseLifecycle keeps one plugin's worker supervised across a
// disable→enable transition and an applied update. Run returns on either; the
// worker relaunches once it is runnable again (from the updated, hash-verified
// artifact after ApplyUpdate) instead of staying down until a server restart.
func (m *integrationManager) superviseLifecycle(ctx context.Context) error {
	if m.buildPending() {
		if err := m.awaitRelaunch(ctx); err != nil {
			return err
		}
	}
	for {
		err := m.Run(ctx)
		if ctx.Err() != nil {
			return err
		}
		if !errors.Is(err, integrationhost.ErrPluginDeactivated) && !errors.Is(err, errIntegrationWorkerUpdated) {
			return err
		}
		if err := m.awaitRelaunch(ctx); err != nil {
			return err
		}
	}
}

func (m *integrationManager) awaitRelaunch(ctx context.Context) error {
	ticker := time.NewTicker(pluginActivationPollInterval)
	defer ticker.Stop()
	for {
		runnable, artifactSHA256, err := m.workerRunnable(ctx)
		if err != nil {
			return err
		}
		if runnable {
			ready, err := m.reloadArtifact(ctx, artifactSHA256)
			var quarantine *integrationWorkerQuarantineError
			if errors.As(err, &quarantine) {
				if qErr := quarantineIntegrationWorker(ctx, m.st, m.pluginID, quarantine.err); qErr != nil {
					return errors.Join(err, qErr)
				}
				if m.logger != nil {
					m.logger.Error("integration worker quarantined", "plugin_id", m.pluginID, "error", quarantine.err)
				}
			}
			if err != nil || ready {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-ticker.C:
		}
	}
}

// reloadArtifact switches the manager to the content-addressed artifact an
// applied update recorded. It verifies the object by digest, holds an
// update-staged candidate until its permissions are reapproved, and registers
// the candidate's outbound declaration before the worker can launch, matching
// the startup build path. It reports false while the candidate must wait.
func (m *integrationManager) reloadArtifact(ctx context.Context, artifactSHA256 string) (bool, error) {
	if m.buildPending() {
		return m.completeDeferredBuild(ctx)
	}
	if !m.artifactReplaced(artifactSHA256) {
		// Retirement dropped this worker's bindings; restore them.
		if err := m.rewireExtensions(); err != nil {
			return false, err
		}
		return true, nil
	}
	if m.lifecycle == nil {
		return false, errors.New("integrationhost: lifecycle unavailable")
	}
	worker, ok, err := m.st.IntegrationWorker(ctx, m.pluginID)
	if err != nil || !ok || worker.ArtifactSHA256 != artifactSHA256 {
		return false, err
	}
	artifact := integrationhost.Artifact{
		PluginID:       m.pluginID,
		Version:        worker.Version,
		Path:           filepath.Join(m.st.IntegrationArtifactRoot(), "sha256", artifactSHA256),
		VerifiedSHA256: artifactSHA256,
	}
	if err := artifact.Verify(integrationhost.Pin{Kind: integrationhost.PinHash, Hash: artifactSHA256}); err != nil {
		return false, quarantineIntegrationWorkerError(err)
	}
	manifest, manifestBinding, found, err := loadActiveIntegrationPackageManifest(artifact.Path, artifactSHA256, m.pluginID)
	if err != nil {
		return false, quarantineIntegrationWorkerError(err)
	}
	declaration := plugin.OutboundDeclaration{PluginID: plugin.ID(m.pluginID)}
	var permissions []string
	if found {
		declaration.Origins = manifest.Outbound
		permissions = packagePermissionKinds(manifest)
	}
	if worker.State == "update-staged" {
		if !found {
			return false, nil
		}
		approved, err := candidatePermissionsApproved(ctx, m.st, m.pluginID, permissions, manifestBinding)
		if err != nil || !approved {
			return false, err
		}
	}
	if err := m.lifecycle.RegisterOutboundDeclaration(ctx, declaration); err != nil {
		return false, quarantineIntegrationWorkerError(err)
	}
	m.mu.Lock()
	m.artifact = artifact
	m.manifest = manifest
	m.hasManifest = found
	m.permissions = permissions
	m.manifestBinding = manifestBinding
	m.mu.Unlock()
	if err := m.rewireExtensions(); err != nil {
		return false, err
	}
	return true, nil
}

func (m *integrationManager) buildPending() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.build != nil
}

// completeDeferredBuild runs the startup build for a worker that was not
// runnable at boot: the same pin verification, quarantine, permission
// reapproval and outbound registration. It reports false while the worker
// still cannot launch.
func (m *integrationManager) completeDeferredBuild(ctx context.Context) (bool, error) {
	m.mu.Lock()
	build := m.build
	m.mu.Unlock()
	built, err := build(ctx)
	if err != nil || built == nil || built.buildPending() {
		return false, err
	}
	m.mu.Lock()
	m.artifact = built.artifact
	m.manifest = built.manifest
	m.hasManifest = built.hasManifest
	m.permissions = built.permissions
	m.manifestBinding = built.manifestBinding
	m.build = nil
	m.mu.Unlock()
	if err := m.rewireExtensions(); err != nil {
		return false, err
	}
	if self := m.manifestSnapshot(); m.extensions != nil && self.hasManifest && len(self.manifest.ExtensionPoints) > 0 {
		m.extensions.readmitChildren(ctx, m.pluginID, m.logger)
	}
	return true, nil
}

func (m *integrationManager) runGeneration(ctx context.Context) (result error) {
	lease := m.fence.Acquire()
	runCtx, cancel := context.WithCancelCause(ctx)
	m.mu.Lock()
	deps := m.deps // setArtworkWriter writes it under mu
	// reloadArtifact swaps these under mu after an applied update.
	artifact, permissions, manifestBinding := m.artifact, m.permissions, m.manifestBinding
	// rewireExtensions swaps these under mu for the launching manifest.
	broker, attenuatedGrant := m.extensionBroker, m.attenuatedGrant
	m.mu.Unlock()
	var grantSource integrationhost.GrantSource = integrationGrantStore{
		st: m.st, declaredPermissions: permissions, manifestBinding: manifestBinding,
	}
	if attenuatedGrant != nil {
		grantSource = attenuatedGrant
	}
	host := integrationhost.NewHost(m.pluginID, deps, grantSource, time.Now)
	sup := integrationhost.NewSupervisor(m.pluginID, artifact, host, m.logger, time.Now)
	sup.SetHardeningShim(m.shimPath)
	sup.SetGenerationLease(lease)
	if broker != nil {
		broker.SetInvoker(m.pluginID, sup)
		defer broker.SetInvoker(m.pluginID, nil)
	}

	m.mu.Lock()
	m.lease = lease
	m.cancelRun = cancel
	m.supervisor = sup
	m.mu.Unlock()
	defer func() {
		cancel(nil)
		retireErr := m.retireLease(lease)
		m.mu.Lock()
		if m.lease == lease {
			m.lease = nil
			m.cancelRun = nil
			m.supervisor = nil
		}
		m.mu.Unlock()
		result = errors.Join(result, retireErr)
	}()

	run := m.runSupervisor
	if run == nil {
		run = sup.Run
	}
	return run(runCtx)
}

func (m *integrationManager) retireGeneration(cause error) error {
	m.mu.Lock()
	cancel := m.cancelRun
	lease := m.lease
	m.mu.Unlock()
	if cancel != nil {
		cancel(cause)
	}
	return m.retireLease(lease)
}

func (m *integrationManager) retireLease(lease *integrationhost.GenerationLease) error {
	retireCtx, stopRetire := context.WithTimeout(context.Background(), m.configuredStopBound())
	defer stopRetire()
	err := lease.Retire(retireCtx)
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.Join(errIntegrationWorkerStop, err)
	}
	return err
}

func (m *integrationManager) waitForRetirement(done <-chan error) error {
	timer := time.NewTimer(m.configuredStopBound())
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return errIntegrationWorkerStop
	}
}

func (m *integrationManager) configuredStopBound() time.Duration {
	if m.stopBound > 0 {
		return m.stopBound
	}
	return integrationWorkerStopBound
}

func (m *integrationManager) waitBeforeRestart(ctx context.Context, delay time.Duration) error {
	if m.waitRestart != nil {
		return m.waitRestart(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-timer.C:
		return nil
	}
}

func (m *integrationManager) runAll(ctx context.Context) error {
	type workerResult struct {
		pluginID string
		err      error
	}
	results := make(chan workerResult, len(m.workers))
	for pluginID, worker := range m.workers {
		go func() {
			results <- workerResult{pluginID: pluginID, err: worker.superviseLifecycle(ctx)}
		}()
	}
	remaining := len(m.workers)
	var terminal []error
	for remaining > 0 {
		result := <-results
		remaining--
		if result.err != nil && !errors.Is(result.err, context.Canceled) {
			terminal = append(terminal, fmt.Errorf("%s: %w", result.pluginID, result.err))
			if m.logger != nil && !errors.Is(result.err, integrationhost.ErrPluginDeactivated) {
				m.logger.Error("integration worker supervision stopped", "plugin", result.pluginID, "error", result.err)
			}
		}
	}
	return errors.Join(terminal...)
}

func superviseIntegrationWorker(ctx context.Context, run func(context.Context) error, waitRestart func(context.Context, time.Duration) error) error {
	backoff := time.Second
	for {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		err := run(ctx)
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		if errors.Is(err, errIntegrationWorkerStop) {
			return err
		}
		if !errors.Is(err, integrationhost.ErrWorkerExited) {
			return err
		}
		if err := waitRestart(ctx, backoff); err != nil {
			return err
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (m *integrationManager) reportDeactivation(ctx context.Context) error {
	state, ok, err := m.st.IntegrationWorker(ctx, m.pluginID)
	if err != nil {
		return errors.Join(integrationhost.ErrPluginDeactivated, err)
	}
	if ok {
		if state.State != "disabled" {
			state.State = "stopped"
		}
		state.LastError = integrationhost.ErrPluginDeactivated.Error()
		if err := m.st.SetIntegrationWorker(ctx, state, time.Now().UTC()); err != nil {
			return errors.Join(integrationhost.ErrPluginDeactivated, err)
		}
	}
	if m.logger != nil {
		m.logger.Info("integration worker canceled after plugin deactivation", "plugin", m.pluginID)
	}
	return integrationhost.ErrPluginDeactivated
}
