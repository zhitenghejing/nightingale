/*
 * Copyright 2022 Nightingale Team
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 *
 */
import React, { useState, useEffect, useContext } from 'react';
import { Form, Input, Button, Radio, message, Space, Dropdown, Menu, Spin } from 'antd';
import { useLocation } from 'react-router-dom';
import { PictureOutlined, UserOutlined, LockOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';

import {
  ifShowCaptcha,
  getCaptcha,
  getSsoConfig,
  getRedirectURL,
  getRedirectURLCAS,
  getRedirectURLOAuth,
  getRedirectURLCustom,
  getRedirectURLDingtalk,
  getRedirectURLFeishu,
  authLogin,
  getRSAConfig,
} from '@/services/login';
import { RsaEncry } from '@/utils/rsa';
import { CommonStateContext } from '@/App';
import { AccessTokenKey } from '@/utils/constant';
import { BRAND_ASSETS, PRODUCT_NAME } from '@/utils/branding';

// @ts-ignore
import useSsoWay from 'plus:/parcels/SSOConfigs/useSsoWay';

import { NAME_SPACE } from './constants';
import './locale';
import './login.less';

const i18nMap = {
  zh_CN: '简体',
  zh_HK: '繁體',
  en_US: 'En',
  ja_JP: '日本語',
  ru_RU: 'Русский',
  id_ID: 'Bahasa Indonesia',
  es_ES: 'Español',
  pt_BR: 'Português',
  ko_KR: '한국어',
  fr_FR: 'Français',
};

export interface DisplayName {
  oidc: string;
  cas: string;
  oauth: string;
  custom?: string;
  dingTalk?: string;
  feishu?: string;
}

// /login?sso=oidc 支持的取值，用于免去手动点击第三方登录链接
const SSO_REDIRECT_GETTERS: Record<string, (redirect: string) => Promise<any>> = {
  oidc: getRedirectURL,
  cas: getRedirectURLCAS,
  oauth: getRedirectURLOAuth,
  oauth2: getRedirectURLOAuth,
  custom: getRedirectURLCustom,
  dingtalk: getRedirectURLDingtalk,
  feishu: getRedirectURLFeishu,
};

function getSsoRedirect(provider: string) {
  return Object.prototype.hasOwnProperty.call(SSO_REDIRECT_GETTERS, provider) ? SSO_REDIRECT_GETTERS[provider] : undefined;
}

async function goToSso(provider: string, redirect: string) {
  const getRedirect = getSsoRedirect(provider);
  if (!getRedirect) return false;
  const { dat } = await getRedirect(redirect);
  const url = provider === 'cas' ? dat?.redirect : dat;
  if (!url) return false;
  if (provider === 'cas') {
    localStorage.setItem('CAS_state', dat.state);
  }
  window.location.href = url;
  return true;
}

export default function Login() {
  const { t, i18n } = useTranslation(NAME_SPACE);
  const [form] = Form.useForm();
  const location = useLocation();
  const { siteInfo } = useContext(CommonStateContext);
  const redirect = (location.search && new URLSearchParams(location.search).get('redirect')) || '';
  const searchParams = new URLSearchParams(location.search);
  // 带 ?admin 表示要用本地账号登录，此时不自动跳转，与 Plus 侧全局自动跳转的约定保持一致
  const ssoWay = searchParams.has('admin') ? '' : (searchParams.get('sso') || '').toLowerCase();
  const [ssoRedirecting, setSsoRedirecting] = useState(!!getSsoRedirect(ssoWay));
  const [mode, setMode] = useState<'local' | 'sso'>('local');
  const [ssoLoading, setSsoLoading] = useState(false);
  const [displayName, setDisplayName] = useState<Partial<DisplayName>>({});
  const providers = (Object.keys(displayName) as (keyof DisplayName)[]).filter((provider) => displayName[provider]);
  const [showcaptcha, setShowcaptcha] = useState(false);
  const [captcha, setCaptcha] = useState<{ imgdata: string; captchaid: string }>();
  const [curLanguage, setCurLanguage] = useState(i18nMap[i18n.language] || i18nMap.zh_CN);
  useSsoWay(redirect);

  useEffect(() => {
    if (!getSsoRedirect(ssoWay)) return;
    goToSso(ssoWay, redirect)
      .then((redirected) => {
        if (!redirected) {
          message.warning(t('sso_no_url', { name: ssoWay }));
          setSsoRedirecting(false);
        }
      })
      .catch(() => setSsoRedirecting(false));
  }, []);

  useEffect(() => {
    if (ssoRedirecting) return;
    getSsoConfig()
      .then(({ dat }) => {
        if (dat) {
          setDisplayName({
            oidc: dat.oidcDisplayName,
            cas: dat.casDisplayName,
            oauth: dat.oauthDisplayName,
            custom: dat.customDisplayName,
            dingTalk: dat.dingTalkDisplayName,
            feishu: dat.feishuDisplayName,
          });
        }
      })
      .catch(() => setDisplayName({}));
  }, [ssoRedirecting]);

  const refreshCaptcha = async (isCurrent = () => true) => {
    const { dat } = await getCaptcha();
    if (!isCurrent()) return;
    if (dat) {
      setCaptcha(dat);
    } else {
      message.warning(t('get_captcha_failed'));
    }
  };

  useEffect(() => {
    if (ssoRedirecting || mode !== 'local') return;
    let active = true;
    ifShowCaptcha()
      .then(({ dat }) => {
        if (!active) return;
        const show = !!dat?.show;
        setShowcaptcha(show);
        if (show) return refreshCaptcha(() => active);
      })
      .catch(() => {
        // Request errors are handled by the shared request client.
      });
    return () => {
      active = false;
    };
  }, [ssoRedirecting, mode]);

  const login = async ({ username, password, verifyvalue }: { username: string; password: string; verifyvalue?: string }) => {
    if (mode !== 'local') return;
    try {
      const {
        dat: { OpenRSA, RSAPublicKey },
      } = await getRSAConfig();
      const authPassword = OpenRSA ? RsaEncry(password, RSAPublicKey) : password;
      if (!authPassword) {
        message.error(t('password_encryption_failed'));
        return;
      }
      const { dat, err } = await authLogin(username, authPassword, captcha?.captchaid, verifyvalue);
      if (!err) {
        localStorage.setItem(AccessTokenKey, dat.access_token);
        localStorage.setItem('refresh_token', dat.refresh_token);
        window.location.href = redirect || '/';
      }
    } catch {
      if (showcaptcha) {
        refreshCaptcha().catch(() => undefined);
      }
    }
  };

  const loginWithSso = async (provider: keyof DisplayName) => {
    setSsoLoading(true);
    try {
      if (await goToSso(provider.toLowerCase(), redirect)) return;
      message.warning(t('sso_no_url', { name: displayName[provider] }));
    } catch {
      // Request errors are handled by the shared request client.
    }
    setSsoLoading(false);
  };

  if (ssoRedirecting) {
    return (
      <div className='login-warp'>
        <Spin size='large' />
      </div>
    );
  }

  return (
    <div className='login-warp'>
      <div className='banner integration'>
        <img src={'/image/login-dashboard.svg'} style={{ margin: '0 60px', zIndex: 5, width: 632 }}></img>
      </div>
      <div className='login-panel'>
        <div className='login-main  integration'>
          <div className='login-title'>
            <img
              src={siteInfo?.login_page_logo_url || (document.body.classList.contains('theme-dark') ? BRAND_ASSETS.dark : BRAND_ASSETS.light)}
              alt={PRODUCT_NAME}
              style={{ width: '120px' }}
            />
            {!siteInfo?.login_page_logo_url && <div className='mt-3 text-[18px] font-semibold'>{PRODUCT_NAME}</div>}
          </div>
          <Form form={form} layout='vertical' requiredMark onFinish={login}>
            {mode === 'local' && (
              <>
                <Form.Item label={t('username')} name='username' rules={[{ required: true, message: t('username_required') }]}>
                  <Input placeholder={t('username_required')} autoComplete='username' prefix={<UserOutlined />} />
                </Form.Item>
                <Form.Item label={t('password')} name='password' preserve={false} rules={[{ required: true, message: t('password_required') }]}>
                  <Input type='password' placeholder={t('password_required')} autoComplete='current-password' prefix={<LockOutlined />} />
                </Form.Item>
                {showcaptcha && (
                  <>
                    <Form.Item label={t('verifyvalue')} name='verifyvalue' preserve={false} rules={[{ required: true, message: t('verifyvalue_required') }]}>
                      <Input placeholder={t('verifyvalue_required')} prefix={<PictureOutlined />} />
                    </Form.Item>
                    <img src={captcha?.imgdata} className='mb-4' onClick={() => refreshCaptcha().catch(() => undefined)} alt={t('click_get_verify')} />
                  </>
                )}
              </>
            )}

            {providers.length > 0 && (
              <Form.Item>
                <div role='radiogroup' aria-label={t('login_mode')}>
                  <Radio.Group name='login-mode' value={mode} onChange={(event) => setMode(event.target.value)} disabled={ssoLoading}>
                    <Space wrap>
                      <Radio value='local'>{t('local_login')}</Radio>
                      <Radio value='sso'>{t('sso_login')}</Radio>
                    </Space>
                  </Radio.Group>
                </div>
              </Form.Item>
            )}

            <Form.Item>
              {mode === 'local' ? (
                <Button type='primary' htmlType='submit'>
                  {t('login')}
                </Button>
              ) : providers.length === 1 ? (
                <Button type='primary' loading={ssoLoading} onClick={() => loginWithSso(providers[0])}>
                  {t('unified_login')}
                </Button>
              ) : (
                <Dropdown
                  trigger={['click']}
                  overlay={
                    <Menu onClick={({ key }) => loginWithSso(key as keyof DisplayName)}>
                      {providers.map((provider) => (
                        <Menu.Item key={provider}>{displayName[provider]}</Menu.Item>
                      ))}
                    </Menu>
                  }
                >
                  <Button type='primary' loading={ssoLoading}>
                    {t('unified_login')}
                  </Button>
                </Dropdown>
              )}
            </Form.Item>
            <div className='text-[14px]'>
              <Space>
                <div>{t('language')}:</div>
                <Dropdown
                  overlay={
                    <Menu
                      onSelect={({ key }) => {
                        i18n.changeLanguage(key);
                        setCurLanguage(i18nMap[key]);
                        localStorage.setItem('language', key);
                      }}
                      selectable
                    >
                      {Object.keys(i18nMap).map((el) => {
                        return <Menu.Item key={el}>{i18nMap[el]}</Menu.Item>;
                      })}
                    </Menu>
                  }
                >
                  <a onClick={(e) => e.preventDefault()}>{curLanguage}</a>
                </Dropdown>
              </Space>
            </div>
          </Form>
        </div>
      </div>
    </div>
  );
}
