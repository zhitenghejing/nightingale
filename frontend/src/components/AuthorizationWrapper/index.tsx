import React, { useContext, useMemo } from 'react';
import _ from 'lodash';
import { useTranslation } from 'react-i18next';
import { CommonStateContext } from '@/App';
import './locale';

interface Props {
  allowedPerms: string | string[];
  children: JSX.Element;
  showUnauthorized?: boolean;
}

export default function index(props: Props) {
  const { t } = useTranslation();
  const { perms, profile } = useContext(CommonStateContext);
  const { allowedPerms, children, showUnauthorized } = props;
  const authorized = useMemo(() => {
    return !!profile?.admin || _.every(_.castArray(allowedPerms), (perm) => _.includes(perms, perm));
  }, [allowedPerms, perms, profile?.admin]);

  if (authorized) {
    return React.cloneElement(children, _.omit(props, ['allowedPerms', 'children', 'showUnauthorized']));
  }
  if (showUnauthorized) {
    return <>{t('unauthorized')}</>;
  }
  return null;
}

export const useIsAuthorized = (allowedPerms: string[]) => {
  const { perms, profile } = useContext(CommonStateContext);
  return useMemo(() => {
    return !!profile?.admin || _.every(_.castArray(allowedPerms), (perm) => _.includes(perms, perm));
  }, [allowedPerms, perms, profile?.admin]);
};

export function useCanOperate() {
  const { perms, profile } = useContext(CommonStateContext);
  return React.useCallback((operation: string) => !!profile?.admin || !!perms?.includes(operation), [perms, profile?.admin]);
}

export function useIsLocalAdmin() {
  const { profile } = useContext(CommonStateContext);
  return !!profile?.admin && profile.person_type !== 'employee' && profile.person_type !== 'engineer';
}
