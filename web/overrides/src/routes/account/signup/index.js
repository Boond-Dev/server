import s from './index.module.styl'
import React from 'react'
import t from '~t'
import registration from '../registration'
import { connect } from 'react-redux'
import { userStatus, errorReason } from '~data/selectors/user'
import { registerWithPassword } from '~data/actions/user'

import { Link } from 'react-router-dom'
import { Helmet } from 'react-helmet'
import { Layout, Text, Label } from '~co/common/form'
import Header, { Title } from '~co/common/header'
import Button from '~co/common/button'
import Preloader from '~co/common/preloader'
import Alert from '~co/common/alert'
import Social from '../social'
import { Error } from '~co/overlay/dialog'

class AccountSignup extends React.Component {
    state = {
        name: '',
        email: '',
        password: '',
        invite: '',
        config: null
    }

    componentDidMount() {
        this.loadConfig()
    }

    loadConfig = () => {
        this.setState({ config: null })
        return registration()
            .then(config => this.setState({ config }))
            .catch(() => this.setState({ config: { unavailable: true } }))
    }

    componentDidUpdate(prev) {
        if (prev.error.register != this.props.error.register)
            Error(this.props.error.register)
    }

    onChangeValue = (e)=>
        this.setState({[e.target.name]: e.target.value})

    onSubmit = (e)=>{
        e.preventDefault()
        this.props.registerWithPassword(this.state)
    }

    render() {
        const status = this.props.status.register
        const { config } = this.state

        if (!config)
            return (
                <Layout>
                    <Preloader />
                </Layout>
            )

        if (!config.signupEnabled)
            return (
                <>
                    <Helmet><title>{t.s('register')}</title></Helmet>
                    <Header data-fancy>
                        <Title>{t.s('startCollecting')}</Title>
                    </Header>
                    <Layout>
                        <Alert variant='danger'>
                            {config.unavailable ? 'Could not load registration settings.' : 'Registration is closed on this Boond server.'}
                        </Alert>
                        {config.unavailable && (
                            <Button as='button' type='button' onClick={this.loadConfig}>Retry</Button>
                        )}
                        <Button
                            as={Link}
                            to='/account/login'
                            variant='primary'
                            data-block>
                            {t.s('signIn')}
                        </Button>
                    </Layout>
                </>
            )

        return (
            <form onSubmit={this.onSubmit}>
                <Helmet><title>{t.s('register')}</title></Helmet>
                <Header data-fancy>
                    <Title>{t.s('startCollecting')}</Title>
                </Header>
                   
                <Layout>
                    <Label>{t.s('username')}</Label>
                    <Text
                        type='text'
                        name='name'
                        disabled={status=='loading'}
                        autoFocus
                        required
                        pattern='[a-zA-Z0-9][a-zA-Z0-9\-_]*'
                        autoCapitalize='none'
                        spellCheck='false'
                        title={t.s('regexAz09_-')}
                        value={this.state.name}
                        onChange={this.onChangeValue} />

                    <Label>{t.s('email')}</Label>
                    <Text
                        type='email'
                        name='email'
                        inputMode='email'
                        autoCapitalize='none'
                        spellCheck='false'
                        disabled={status=='loading'}
                        required
                        value={this.state.email}
                        onChange={this.onChangeValue} />

                    <Label>{t.s('password')}</Label>
                    <Text
                        type='password'
                        name='password'
                        disabled={status=='loading'}
                        required
                        value={this.state.password}
                        onChange={this.onChangeValue} />

                    {config.inviteRequired && (
                        <>
                            <Label>Invite code</Label>
                            <Text
                                type='text'
                                name='invite'
                                disabled={status=='loading'}
                                required
                                autoComplete='off'
                                autoCapitalize='none'
                                spellCheck='false'
                                value={this.state.invite}
                                onChange={this.onChangeValue} />
                        </>
                    )}

                    {status == 'loading' ? (
                        <Button variant='flat' data-block>
                            <Preloader />
                        </Button>
                    ) : (
                        <Button
                            as='input'
                            type='submit'
                            variant='primary'
                            data-block
                            value={t.s('register')} />
                    )}

                    <div className={s.acceptLicence}>
                        <span dangerouslySetInnerHTML={{__html: t.format('privacyTermsFull', `<a href='https://help.raindrop.io/terms' target='_blank'>${t.s('termsOfService')}</a>`, `<a href='https://help.raindrop.io/privacy' target='_blank'>${t.s('privacyPolicy')}</a>`)}} />
                    </div>                    

                    {!config.inviteRequired && (
                        <Social 
                            {...this.props}
                            disabled={status == 'loading'} />
                    )}

                    <Button
                        as={Link}
                        to='/account/login'
                        variant='link'
                        data-block>
                        {t.s('signIn')}
                    </Button>
                </Layout>
            </form>
        )
    }
}

export default connect(
    state=>({
        status: userStatus(state),
		error: errorReason(state)
    }),
    { registerWithPassword }
)(AccountSignup)
