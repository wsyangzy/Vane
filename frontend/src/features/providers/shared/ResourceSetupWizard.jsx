import { useEffect, useRef, useState } from 'react';
import ChannelSetupDialog from './ChannelSetupDialog.jsx';
import useChannelSetupNavigation from './useChannelSetupNavigation.js';

export default function ResourceSetupWizard({
  provider,
  caption,
  ariaLabel,
  steps,
  completeLabel,
  loading,
  onCancel,
  renderForm
}) {
  const saving = useRef(false);
  const [navigationError, setNavigationError] = useState('');
  const [nestedStepOpen, setNestedStepOpen] = useState(false);
  const navigation = useChannelSetupNavigation({ loading, saving, setError: setNavigationError });
  const resetNavigation = navigation.reset;
  const stepSignature = steps.map((item) => item.section).join('|');
  const previousStepSignature = useRef(stepSignature);
  useEffect(() => {
    if (previousStepSignature.current === stepSignature) return;
    previousStepSignature.current = stepSignature;
    setNestedStepOpen(false);
    resetNavigation();
  }, [resetNavigation, stepSignature]);
  const section = steps[navigation.step].section;
  const content = renderForm({
    formId: navigation.formId,
    step: navigation.step,
    section,
    advance: navigation.advance,
    onFormStepChange: setNestedStepOpen
  });

  return (
    <ChannelSetupDialog
      provider={provider}
      caption={caption}
      ariaLabel={ariaLabel}
      steps={steps}
      step={navigation.step}
      furthestStep={navigation.furthestStep}
      panels={[{ steps: steps.map((_, index) => index), content }]}
      formId={navigation.formId}
      onStepChange={navigation.navigate}
      onNext={navigation.next}
      onDraftChange={navigation.cancelPendingNavigation}
      onClose={onCancel}
      onComplete={() => document.getElementById(navigation.formId)?.requestSubmit()}
      loading={loading}
      error={navigationError}
      completeLabel={completeLabel}
      showCompletionNote={false}
      compactLastStep={false}
      compactLayout
      showFooter={!nestedStepOpen}
      showProgress={!nestedStepOpen}
      headingTitle={nestedStepOpen ? '编辑端点名称' : undefined}
      headingDescription={nestedStepOpen ? '确认复制端点名称后创建凭证分组。' : undefined}
    />
  );
}
