import { createContext, useContext, useId, type ReactNode } from 'react';
import { AlertTriangle, CheckCircle2, Info } from 'lucide-react';

interface FieldAria {
  describedBy?: string;
  errorId?: string;
  invalid: boolean;
}

const FieldContext = createContext<FieldAria | null>(null);

interface FieldProps {
  label: string;
  htmlFor?: string;
  help?: ReactNode;
  error?: string;
  children: ReactNode;
}

export function Field({ label, htmlFor, help, error, children }: FieldProps) {
  const autoId = useId();
  const base = htmlFor ?? `settings-field-${autoId.replace(/:/g, '')}`;
  const helpId = `${base}-help`;
  const errorId = `${base}-error`;
  const describedBy = [help ? helpId : null, error ? errorId : null]
    .filter(Boolean)
    .join(' ');
  const aria: FieldAria = {
    describedBy: describedBy || undefined,
    errorId: error ? errorId : undefined,
    invalid: Boolean(error),
  };
  return (
    <div className="settings-field">
      {htmlFor ? (
        <label className="settings-label" htmlFor={htmlFor}>
          {label}
        </label>
      ) : (
        <span className="settings-label">{label}</span>
      )}
      <FieldContext.Provider value={aria}>{children}</FieldContext.Provider>
      {help && (
        <div id={helpId} className="settings-help">
          {help}
        </div>
      )}
      {error && (
        <div id={errorId} className="settings-field-error" role="alert">
          {error}
        </div>
      )}
    </div>
  );
}

interface TextInputProps {
  id: string;
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  type?: 'text' | 'password';
  autoComplete?: string;
  spellCheck?: boolean;
  invalid?: boolean;
  disabled?: boolean;
  mono?: boolean;
}

export function TextInput({
  id,
  value,
  onChange,
  placeholder,
  type = 'text',
  autoComplete,
  spellCheck,
  invalid,
  disabled,
  mono,
}: TextInputProps) {
  const aria = useContext(FieldContext);
  return (
    <input
      id={id}
      type={type}
      className={`settings-input${mono ? ' settings-input-mono' : ''}`}
      value={value}
      placeholder={placeholder}
      autoComplete={autoComplete}
      spellCheck={spellCheck}
      disabled={disabled}
      aria-invalid={invalid || aria?.invalid || undefined}
      aria-describedby={aria?.describedBy}
      aria-errormessage={aria?.errorId}
      onChange={(event) => onChange(event.target.value)}
    />
  );
}

interface NumberInputProps {
  id: string;
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  invalid?: boolean;
  disabled?: boolean;
}

export function NumberInput({ id, value, onChange, placeholder, invalid, disabled }: NumberInputProps) {
  const aria = useContext(FieldContext);
  return (
    <input
      id={id}
      type="text"
      inputMode="numeric"
      autoComplete="off"
      className="settings-input"
      value={value}
      placeholder={placeholder}
      disabled={disabled}
      aria-invalid={invalid || aria?.invalid || undefined}
      aria-describedby={aria?.describedBy}
      aria-errormessage={aria?.errorId}
      onChange={(event) => onChange(event.target.value)}
    />
  );
}

interface TextAreaProps {
  id: string;
  value: string;
  onChange: (value: string) => void;
  rows?: number;
  invalid?: boolean;
  disabled?: boolean;
}

export function TextArea({ id, value, onChange, rows, invalid, disabled }: TextAreaProps) {
  const aria = useContext(FieldContext);
  return (
    <textarea
      id={id}
      className="settings-input settings-textarea"
      rows={rows}
      value={value}
      disabled={disabled}
      aria-invalid={invalid || aria?.invalid || undefined}
      aria-describedby={aria?.describedBy}
      aria-errormessage={aria?.errorId}
      onChange={(event) => onChange(event.target.value)}
    />
  );
}

export interface SelectOption {
  value: string;
  label: string;
}

interface SelectProps {
  id: string;
  value: string;
  options: SelectOption[];
  onChange: (value: string) => void;
  disabled?: boolean;
  invalid?: boolean;
}

export function Select({ id, value, options, onChange, disabled, invalid }: SelectProps) {
  const aria = useContext(FieldContext);
  return (
    <select
      id={id}
      className="settings-input settings-select"
      value={value}
      disabled={disabled}
      aria-invalid={invalid || aria?.invalid || undefined}
      aria-describedby={aria?.describedBy}
      aria-errormessage={aria?.errorId}
      onChange={(event) => onChange(event.target.value)}
    >
      {options.map((option) => (
        <option key={option.value} value={option.value}>
          {option.label}
        </option>
      ))}
    </select>
  );
}

interface ToggleProps {
  id?: string;
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
  help?: string;
  error?: string;
}

export function Toggle({ id, label, checked, onChange, disabled, help, error }: ToggleProps) {
  const autoId = useId();
  const base = id ?? `settings-toggle-${autoId.replace(/:/g, '')}`;
  const helpId = `${base}-help`;
  const errorId = `${base}-error`;
  const describedBy = [help ? helpId : null, error ? errorId : null]
    .filter(Boolean)
    .join(' ');
  return (
    <div className="settings-field">
      <button
        id={base}
        type="button"
        role="switch"
        aria-checked={checked}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy || undefined}
        aria-errormessage={error ? errorId : undefined}
        className="settings-toggle"
        disabled={disabled}
        onClick={() => onChange(!checked)}
      >
        <span className="settings-toggle-track">
          <span className="settings-toggle-thumb" />
        </span>
        <span>{label}</span>
      </button>
      {help && (
        <div id={helpId} className="settings-help">
          {help}
        </div>
      )}
      {error && (
        <div id={errorId} className="settings-field-error" role="alert">
          {error}
        </div>
      )}
    </div>
  );
}

export interface SegmentedOption {
  value: string;
  label: string;
}

interface SegmentedProps {
  id?: string;
  label: string;
  value: string;
  options: SegmentedOption[];
  onChange: (value: string) => void;
  disabled?: boolean;
  help?: string;
  error?: string;
}

export function Segmented({
  id,
  label,
  value,
  options,
  onChange,
  disabled,
  help,
  error,
}: SegmentedProps) {
  const autoId = useId();
  const base = id ?? `settings-segmented-${autoId.replace(/:/g, '')}`;
  const labelId = `${base}-label`;
  const helpId = `${base}-help`;
  const errorId = `${base}-error`;
  const describedBy = [help ? helpId : null, error ? errorId : null]
    .filter(Boolean)
    .join(' ');
  return (
    <div className="settings-field">
      <span className="settings-label" id={labelId}>
        {label}
      </span>
      <div
        className="settings-segmented"
        role="group"
        aria-labelledby={labelId}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy || undefined}
        aria-errormessage={error ? errorId : undefined}
      >
        {options.map((option) => (
          <button
            key={option.value}
            type="button"
            className="settings-segment"
            aria-pressed={value === option.value}
            disabled={disabled}
            onClick={() => onChange(option.value)}
          >
            {option.label}
          </button>
        ))}
      </div>
      {help && (
        <div id={helpId} className="settings-help">
          {help}
        </div>
      )}
      {error && (
        <div id={errorId} className="settings-field-error" role="alert">
          {error}
        </div>
      )}
    </div>
  );
}

interface NoticeProps {
  tone?: 'info' | 'success' | 'warning' | 'danger';
  children: ReactNode;
}

export function Notice({ tone = 'info', children }: NoticeProps) {
  const Icon = tone === 'success' ? CheckCircle2 : tone === 'info' ? Info : AlertTriangle;
  return (
    <div
      className={`settings-notice ${tone}`}
      role={tone === 'danger' ? 'alert' : 'status'}
    >
      <Icon size={14} className="settings-notice-icon" aria-hidden="true" />
      <div className="settings-notice-content">{children}</div>
    </div>
  );
}


