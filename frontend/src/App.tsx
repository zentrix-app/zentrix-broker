import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Account, Client, PushResult, SimulatorState, WebhookLogItem } from './types';
import { api } from './lib/api';
import { IS_OPERATOR, goToSignIn } from './lib/mode';
import { setOperatorToken } from './lib/operator';
import { usePolling } from './lib/usePolling';
import { PersonalArea } from './components/personal/PersonalArea';
import { ChaosPanel } from './components/chaos/ChaosPanel';
import { Terminal } from './components/terminal/Terminal';
import { AppView, NavTabs, TerminalHeader } from './components/terminal/TerminalHeader';
import { UserPicker } from './components/users/UserPicker';
import { Place } from './components/users/TierFields';
import { CreateClientModal } from './components/users/CreateClientModal';
import { MemberStart } from './components/users/MemberStart';
import { Brand, SecondaryButton } from './components/ui';

const ACCOUNT_KEY = 'zentrix-sim.account';
const defaultBalance = (a: Account) => (a.currency === 'USC' ? '1000000000' : '10000000');

export const App: React.FC = () => {
  const [accountNumber, setAccountNumber] = useState<string | null>(
    () => new URLSearchParams(location.search).get('account') || localStorage.getItem(ACCOUNT_KEY),
  );
  const [view, setView] = useState<AppView>('terminal');
  // The place in the tree that the new client starts with; null while the form is closed.
  const [creating, setCreating] = useState<Place | null>(null);
  // Something was stored here that Zentrix did not take.
  const [unsent, setUnsent] = useState(false);
  const sent = (results: (PushResult | undefined)[]) => setUnsent(results.some((r) => !r?.delivered));

  const state = usePolling<SimulatorState>(api.getState, 2000);
  const accounts = useMemo(
    () => (state.data ? Object.values(state.data.accounts ?? {}).sort((a, b) => a.account_number.localeCompare(b.account_number)) : []),
    [state.data],
  );
  // Clients in the order their first account was opened; clients without one go last.
  const clients = useMemo(() => {
    if (!state.data) return null;
    const first = (id: string) => accounts.find((a) => a.client_id === id)?.account_number ?? '~';
    return Object.values(state.data.clients ?? {}).sort((a, b) => first(a.client_id).localeCompare(first(b.client_id)));
  }, [state.data, accounts]);
  const balances = useMemo(() => {
    const out: Record<string, string> = {};
    for (const a of accounts) out[a.account_number] = state.data?.balances?.[a.account_number] ?? defaultBalance(a);
    return out;
  }, [accounts, state.data]);

  const chosen = accounts.find((a) => a.account_number === accountNumber);
  // A customer goes straight to his first account; an operator picks somebody's.
  const account = chosen ?? (IS_OPERATOR ? null : (accounts[0] ?? null));
  const client = account ? (clients ?? []).find((c) => c.client_id === account.client_id) ?? null : null;
  const inTerminal = Boolean(account && client);

  const quotes = usePolling(inTerminal ? api.quotes : null, 1000, [inTerminal]);
  const accountView = usePolling(account ? () => api.accountView(account.account_number) : null, 1000, [account?.account_number]);

  useEffect(() => {
    if (accountNumber) localStorage.setItem(ACCOUNT_KEY, accountNumber);
    else localStorage.removeItem(ACCOUNT_KEY);
  }, [accountNumber]);

  // A remembered account that no longer exists sends the user back to the picker.
  useEffect(() => {
    if (state.data && accountNumber && !chosen) setAccountNumber(null);
  }, [state.data, accountNumber, chosen]);

  // broker-sim logs every webhook itself (Chaos → Webhook gửi sang Zentrix).
  const logWebhook = useCallback((_: WebhookLogItem) => undefined, []);

  const refreshAll = useCallback(() => {
    state.reload();
    quotes.reload();
    accountView.reload();
  }, [state, quotes, accountView]);

  const pick = (_: Client, a: Account) => {
    setAccountNumber(a.account_number);
    setView('terminal');
  };
  const signOut = async () => {
    setOperatorToken('');
    await api.logout();
    goToSignIn();
  };
  const changeUser = async () => {
    if (!IS_OPERATOR) return signOut();
    setAccountNumber(null);
    setView('terminal');
  };

  const modal = (
    creating && (
      <CreateClientModal
        place={creating}
        clients={clients ?? []}
        onClose={() => setCreating(null)}
        onCreated={(_, webhook) => {
          setCreating(null);
          sent([webhook]);
          state.reload();
        }}
      />
    )
  );

  const pickerHeader = (
    <header className="flex h-14 shrink-0 items-center gap-4 border-b border-line bg-surface px-4">
      <Brand onClick={() => setView('terminal')} />
      <div className="ml-auto flex items-center gap-2">
        <NavTabs view={view === 'chaos' ? 'chaos' : ('none' as AppView)} onChange={setView} locked={['personal']} />
        <SecondaryButton className="h-8" onClick={signOut}>
          Đăng xuất
        </SecondaryButton>
      </div>
    </header>
  );

  if (!IS_OPERATOR && !inTerminal) {
    return <MemberStart client={clients?.[0] ?? null} offline={Boolean(state.error)} onOpened={state.reload} onRetry={state.reload} onLogout={changeUser} />;
  }

  if (!inTerminal && view === 'chaos') {
    return (
      <div className="flex h-dvh flex-col overflow-hidden bg-bg">
        {pickerHeader}
        <main className="flex min-h-0 flex-1 overflow-hidden">
          <ChaosPanel
            closedTrades={state.data?.trades ?? []}
            clawbacks={state.data?.clawbacks ?? []}
            onRefreshState={state.reload}
          />
        </main>
      </div>
    );
  }

  if (!inTerminal) {
    return (
      <>
        <UserPicker
          clients={clients}
          accounts={accounts}
          balances={balances}
          offline={Boolean(state.error)}
          unsent={unsent}
          onResend={async () => sent(await api.pushAll().then((r) => r.webhooks, () => [undefined]))}
          header={pickerHeader}
          onPick={pick}
          onCreateClient={setCreating}
          onOpenAccount={async (c) => {
            sent([(await api.createAccount({ client_id: c.client_id, push: true })).webhook]);
            await state.reload();
          }}
          onDeleteClient={async (c) => {
            await api.deleteClient(c.client_id);
            await state.reload();
          }}
          onResetAccount={async (a) => {
            await api.resetAccount(a.account_number);
            await state.reload();
          }}
          onRetry={state.reload}
        />
        {modal}
      </>
    );
  }

  const clientAccounts = accounts.filter((a) => a.client_id === client!.client_id);
  const header = (
    <TerminalHeader
      view={view}
      client={client!}
      accounts={clientAccounts}
      active={account!}
      balances={balances}
      accountView={accountView.data}
      onSelect={(a) => setAccountNumber(a.account_number)}
      onChangeUser={changeUser}
      onChangeView={setView}
      onRefresh={refreshAll}
      onBrand={IS_OPERATOR ? changeUser : () => setView('terminal')}
    />
  );

  if (view === 'terminal') {
    return (
      <Terminal
        client={client!}
        accounts={clientAccounts}
        account={account!}
        balances={balances}
        quotes={quotes.data}
        view={accountView.data}
        trades={state.data?.trades ?? null}
        clawbacks={state.data?.clawbacks ?? []}
        offline={Boolean(quotes.error || state.error)}
        header={header}
        onSelectAccount={(a) => setAccountNumber(a.account_number)}
        onChangeUser={changeUser}
        onRefresh={refreshAll}
        onChanged={refreshAll}
      />
    );
  }

  // Personal Area and Chaos Panel keep their own (legacy) styling inside the new header.
  return (
    <div className="flex h-dvh flex-col overflow-hidden bg-bg">
      {header}
      <main className="flex min-h-0 flex-1 overflow-hidden">
        {view === 'personal' ? (
          <PersonalArea
            currentClient={client}
            clients={clients ?? []}
            accounts={accounts}
            balances={balances}
            onAccountCreated={state.reload}
            onClientUpdated={state.reload}
            onWebhookLogged={logWebhook}
          />
        ) : (
          <ChaosPanel
            closedTrades={state.data?.trades ?? []}
            clawbacks={state.data?.clawbacks ?? []}
            onRefreshState={state.reload}
          />
        )}
      </main>
    </div>
  );
};
