import React from 'react';
import { Client, Tier } from '../../types';

export interface Place {
  tier: Tier | '';
  parent: string;
}

interface Props {
  clients: Client[];
  /** The client being edited; it cannot be its own parent. */
  clientId?: string;
  value: Place;
  onChange: (place: Place) => void;
  labelClassName: string;
  selectClassName: string;
}

/** Place of a client in the broker's rebate tree. A tier can be changed but not removed. */
export const TierFields: React.FC<Props> = ({ clients, clientId, value, onChange, labelClassName, selectClassName }) => {
  const saved = clients.find((c) => c.client_id === clientId)?.tier;
  const candidates = (tier: Tier) => clients.filter((c) => c.tier === tier && c.client_id !== clientId);
  const parents = value.tier === 'F1' ? candidates('F0') : [...candidates('F1'), ...candidates('F0')];

  // Picked for the operator only when there is no choice: a wrong F0 would be paid.
  const onlyF0 = candidates('F0').length === 1 ? candidates('F0')[0].client_id : '';
  const changeTier = (tier: Tier | '') => onChange({ tier, parent: tier === 'F1' ? onlyF0 : '' });

  return (
    <>
      <label className="block">
        <span className={labelClassName}>Cấp trong cây hoàn phí</span>
        <select value={value.tier} onChange={(e) => changeTier(e.target.value as Tier | '')} className={selectClassName}>
          {!saved && <option value="">Chưa khai báo</option>}
          <option value="F0">F0 (master)</option>
          <option value="F1">F1 (đại lý)</option>
          <option value="F2">F2 (trader)</option>
        </select>
      </label>
      {(value.tier === 'F1' || value.tier === 'F2') && (
        <label className="block">
          <span className={labelClassName}>Tuyến trên</span>
          <select
            required={value.tier === 'F1'}
            value={value.parent}
            onChange={(e) => onChange({ ...value, parent: e.target.value })}
            className={selectClassName}
          >
            <option value="">{value.tier === 'F1' ? 'Chọn F0' : 'Chưa thuộc ai (lệnh chờ xếp nhánh)'}</option>
            {value.parent && !parents.some((c) => c.client_id === value.parent) && <option value={value.parent}>{value.parent}</option>}
            {parents.map((c) => (
              <option key={c.client_id} value={c.client_id}>
                {`${c.tier} · ${c.name} (${c.client_id})`}
              </option>
            ))}
          </select>
        </label>
      )}
    </>
  );
};
